package openai

import (
	"fmt"
	"math"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
)

func OpenaiRealtimeHandler(c *gin.Context, info *relaycommon.RelayInfo) (*types.NewAPIError, *dto.RealtimeUsage) {
	if info == nil || info.ClientWs == nil || info.TargetWs == nil {
		return types.NewError(fmt.Errorf("invalid websocket connection"), types.ErrorCodeBadResponse), nil
	}

	// Direct callers can enter without a channel pricing snapshot. Resolve
	// it once before the readers start. HandleGroupRatio marks a free group
	// with GroupSpecialRatio=-1 or HasSpecialRatio, so zero stays free.
	if info.PriceData.GroupRatioInfo == (hosttypes.GroupRatioInfo{}) && info.PriceData.ModelRatio == 0 && !info.PriceData.FreeModel {
		info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)
		info.PriceData.ModelRatio, _, _ = ratio_setting.GetModelRatio(info.OriginModelName)
	}

	info.IsStream = true
	clientConn := info.ClientWs
	targetConn := info.TargetWs

	clientClosed := make(chan struct{})
	targetClosed := make(chan struct{})
	sendChan := make(chan []byte, 100)
	receiveChan := make(chan []byte, 100)
	errChan := make(chan error, 2)

	var tracker realtimeUsageTracker
	sumUsage := &dto.RealtimeUsage{}
	var readers sync.WaitGroup
	readers.Add(2)
	defer func() {
		// A reader can still be settling usage when the other side disconnects.
		// Unblock both sockets and join before the handler's final accounting and
		// shutdown request tracking are allowed to finish.
		_ = clientConn.Close()
		_ = targetConn.Close()
		readers.Wait()
	}()

	gopool.Go(func() {
		defer readers.Done()
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in client reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := clientConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from client: %v", err)
					}
					close(clientClosed)
					return
				}

				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				if _, err := tracker.observe(info, *realtimeEvent, true); err != nil {
					errChan <- fmt.Errorf("error counting client usage: %w", err)
					return
				}

				err = helper.WssString(c, targetConn, string(message))
				if err != nil {
					errChan <- fmt.Errorf("error writing to target: %v", err)
					return
				}

				select {
				case sendChan <- message:
				default:
				}
			}
		}
	})

	gopool.Go(func() {
		defer readers.Done()
		defer func() {
			if r := recover(); r != nil {
				errChan <- fmt.Errorf("panic in target reader: %v", r)
			}
		}()
		for {
			select {
			case <-c.Done():
				return
			default:
				_, message, err := targetConn.ReadMessage()
				if err != nil {
					if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
						errChan <- fmt.Errorf("error reading from target: %v", err)
					}
					close(targetClosed)
					return
				}
				info.SetFirstResponseTime()
				realtimeEvent := &dto.RealtimeEvent{}
				err = common.Unmarshal(message, realtimeEvent)
				if err != nil {
					errChan <- fmt.Errorf("error unmarshalling message: %v", err)
					return
				}

				usage, err := tracker.observe(info, *realtimeEvent, false)
				if err != nil {
					errChan <- fmt.Errorf("error counting server usage: %w", err)
					return
				}
				if usage != nil {
					if err := preConsumeUsage(c, info, usage, sumUsage); err != nil {
						errChan <- fmt.Errorf("error reserving realtime usage: %w", err)
						return
					}
				}

				outMessage := message
				hasError := realtimeEvent.Type == dto.RealtimeEventTypeError || realtimeEvent.Error != nil
				if realtimeEvent.Type == dto.RealtimeEventTypeResponseDone {
					response := gjson.GetBytes(message, "response")
					hasError = hasError || response.Get("status").Str == "failed" || response.Get("status_details.error").Type != gjson.Null || response.Get("error").Type != gjson.Null
				}
				if hasError {
					outMessage = []byte(common.PublicErrorFieldsJSON(string(message)))
				}
				if realtimeEvent.Type == dto.RealtimeEventTypeError {
					if overrideText, ok := service.ErrorOverrideForChannelError(info.ChannelSetting, string(message)); ok {
						logger.LogError(c, "realtime upstream error event (masked for user): "+common.LocalLogPreview(string(message)))
						if masked, marshalErr := common.Marshal(map[string]any{
							"type": dto.RealtimeEventTypeError,
							"error": map[string]any{
								"type":    "upstream_error",
								"message": overrideText,
							},
						}); marshalErr == nil {
							outMessage = masked
						}
					}
				}
				outMessage, err = info.RewriteModelForPublicResponse(
					outMessage,
					"model",
					"session.model",
					"response.model",
					"item.model",
				)
				if err != nil {
					errChan <- fmt.Errorf("rewrite realtime response model: %v", err)
					return
				}
				err = helper.WssString(c, clientConn, string(outMessage))
				if err != nil {
					errChan <- fmt.Errorf("error writing to client: %v", err)
					return
				}

				select {
				case receiveChan <- message:
				default:
				}
			}
		}
	})

	select {
	case <-clientClosed:
	case <-targetClosed:
	case err := <-errChan:
		//return service.OpenAIErrorWrapper(err, "realtime_error", http.StatusInternalServerError), nil
		logger.LogError(c, "realtime error: "+err.Error())
	case <-c.Done():
	}

	// Join before reading the final usage too: the target reader may have been
	// inside preConsumeUsage when the client side closed.
	_ = clientConn.Close()
	_ = targetConn.Close()
	readers.Wait()

	if tracker.local.TotalTokens != 0 {
		if err := preConsumeUsage(c, info, &tracker.local, sumUsage); err != nil {
			logger.LogError(c, "final realtime reservation failed: "+err.Error())
		}
	}
	return nil, sumUsage
}

// Both readers contribute to the local estimate. Detach a completed response
// before reserving funds so a rejected hold cannot replay it during shutdown.
type realtimeUsageTracker struct {
	mu    sync.Mutex
	local dto.RealtimeUsage
}

func (t *realtimeUsageTracker) observe(info *relaycommon.RelayInfo, event dto.RealtimeEvent, client bool) (*dto.RealtimeUsage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if client && event.Type == dto.RealtimeEventTypeSessionUpdate && event.Session != nil && event.Session.Tools != nil {
		info.RealtimeTools = event.Session.Tools
	}
	if !client && (event.Type == dto.RealtimeEventTypeSessionUpdated || event.Type == dto.RealtimeEventTypeSessionCreated) {
		if event.Session != nil {
			info.InputAudioFormat = common.GetStringIfEmpty(event.Session.InputAudioFormat, info.InputAudioFormat)
			info.OutputAudioFormat = common.GetStringIfEmpty(event.Session.OutputAudioFormat, info.OutputAudioFormat)
		}
		return nil, nil
	}
	done := !client && event.Type == dto.RealtimeEventTypeResponseDone
	if done && event.Response != nil && event.Response.Usage != nil {
		t.local = dto.RealtimeUsage{}
		return event.Response.Usage, nil
	}
	text, audio, err := service.CountTokenRealtime(info, event, info.GetUpstreamModelName())
	if err != nil {
		return nil, err
	}
	t.local.TotalTokens += text + audio
	if client || done {
		t.local.InputTokens += text + audio
		t.local.InputTokenDetails.TextTokens += text
		t.local.InputTokenDetails.AudioTokens += audio
	} else {
		t.local.OutputTokens += text + audio
		t.local.OutputTokenDetails.TextTokens += text
		t.local.OutputTokenDetails.AudioTokens += audio
	}
	if !done {
		return nil, nil
	}
	info.IsFirstRequest = false
	completed := t.local
	t.local = dto.RealtimeUsage{}
	return &completed, nil
}

func preConsumeUsage(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.RealtimeUsage, totalUsage *dto.RealtimeUsage) error {
	if usage == nil || totalUsage == nil {
		return fmt.Errorf("invalid usage pointer")
	}
	// Validate the whole report before changing the running totals.
	next := *totalUsage
	for _, counter := range []struct {
		total *int
		added int
	}{
		{&next.TotalTokens, usage.TotalTokens},
		{&next.InputTokens, usage.InputTokens},
		{&next.OutputTokens, usage.OutputTokens},
		{&next.InputTokenDetails.CachedTokens, usage.InputTokenDetails.CachedTokens},
		{&next.InputTokenDetails.TextTokens, usage.InputTokenDetails.TextTokens},
		{&next.InputTokenDetails.AudioTokens, usage.InputTokenDetails.AudioTokens},
		{&next.OutputTokenDetails.TextTokens, usage.OutputTokenDetails.TextTokens},
		{&next.OutputTokenDetails.AudioTokens, usage.OutputTokenDetails.AudioTokens},
	} {
		if counter.added < 0 || *counter.total > math.MaxInt-counter.added {
			return fmt.Errorf("invalid realtime token count")
		}
		*counter.total += counter.added
	}
	*totalUsage = next
	if info.Billing != nil {
		return service.PreWssConsumeQuota(ctx, info, totalUsage)
	}
	return service.PreWssConsumeQuota(ctx, info, usage)
}
