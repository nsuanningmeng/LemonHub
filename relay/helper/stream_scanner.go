package helper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/gin-gonic/gin"
)

const (
	InitialScannerBufferSize    = 64 << 10  // 64KB (64*1024)
	DefaultMaxScannerBufferSize = 128 << 20 // 64MB (64*1024*1024) default SSE buffer size
	DefaultPingInterval         = 10 * time.Second
	// streamWriteTimeout bounds a single blocked write to a slow client so the
	// unconditional wg.Wait() in cleanup can always finish. Without it, a slow
	// but connected client (full TCP buffer, no server WriteTimeout) could hang
	// the handler forever.
	streamWriteTimeout = 30 * time.Second
)

func getScannerBufferSize() int {
	if constant.StreamScannerMaxBufferMB > 0 {
		return constant.StreamScannerMaxBufferMB << 20
	}
	return DefaultMaxScannerBufferSize
}

func NewStreamScanner(reader io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, InitialScannerBufferSize), getScannerBufferSize())
	return scanner
}

// SSEErrorEvent reports an explicit failure from an SSE event field.
// Keep only one bit of event state, never the upstream error text.
func SSEErrorEvent(line string) bool {
	switch strings.TrimSpace(strings.TrimPrefix(line, "event:")) {
	case "error", "response.error", "response.failed":
		return true
	}
	return false
}

func copyCodexSSEHeaders(c *gin.Context, resp *http.Response) {
	if c == nil || c.Writer == nil || resp == nil {
		return
	}
	// codex
	for _, name := range []string{"X-Reasoning-Included", "X-Codex-Turn-State"} {
		values := resp.Header.Values(name)
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			if value != "" {
				c.Writer.Header().Add(name, value)
			}
		}
	}
}

// ExtendWriteDeadline pushes the connection write deadline forward before each
// stream write. Best-effort: writers that don't support deadlines (e.g.
// httptest recorders) are silently ignored.
func ExtendWriteDeadline(c *gin.Context) {
	if c == nil || c.Writer == nil {
		return
	}
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(streamWriteTimeout))
}

// An HTTP/2 write deadline can reset the stream even when no write is
// pending. The scanner's idle timeout owns the wait for the next frame.
func clearWriteDeadline(c *gin.Context) {
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Time{})
}

func StreamScannerHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, dataHandler func(data string, sr *StreamResult)) {
	StreamScannerHandlerWithFirstResponse(c, resp, info, nil, dataHandler)
}

// StreamScannerHandlerWithFirstResponse records latency on the first data frame
// matching hasOutput. All frames still reach the handler, including role-only
// deltas and usage metadata. Passing nil preserves first-data-frame timing.
func StreamScannerHandlerWithFirstResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo, hasOutput func(string) bool, dataHandler func(data string, sr *StreamResult)) {

	if resp == nil || dataHandler == nil {
		return
	}

	c.Set("relay_stream_data_written", false)
	// 无条件新建 StreamStatus
	info.StreamStatus = relaycommon.NewStreamStatus()

	ctx, cancel := context.WithCancel(context.Background())

	streamingTimeout := time.Duration(constant.StreamingTimeout) * time.Second
	if streamingTimeout <= 0 {
		// A nonpositive STREAMING_TIMEOUT must not panic after pre-consume.
		// Fall back to the documented no-response timeout.
		streamingTimeout = 5 * time.Minute
	}

	var (
		stopChan    = make(chan bool, 3) // 增加缓冲区避免阻塞
		scanner     = NewStreamScanner(resp.Body)
		ticker      = time.NewTicker(streamingTimeout)
		pingTicker  *time.Ticker
		writeMutex  sync.Mutex     // Mutex to protect concurrent writes
		wg          sync.WaitGroup // 用于等待所有 goroutine 退出
		cleanupOnce sync.Once
		stopOnce    sync.Once
	)

	stop := func() {
		stopOnce.Do(func() {
			close(stopChan)
		})
	}

	generalSettings := operation_setting.GetGeneralSetting()
	pingEnabled := generalSettings.PingIntervalEnabled && !info.DisablePing
	pingInterval := time.Duration(generalSettings.PingIntervalSeconds) * time.Second
	if pingInterval <= 0 {
		pingInterval = DefaultPingInterval
	}

	if pingEnabled {
		pingTicker = time.NewTicker(pingInterval)
	}

	logger.LogDebug(c, "relay timeout seconds: %d", common.RelayTimeout)
	logger.LogDebug(c, "relay max idle conns: %d", common.RelayMaxIdleConns)
	logger.LogDebug(c, "relay max idle conns per host: %d", common.RelayMaxIdleConnsPerHost)
	logger.LogDebug(c, "streaming timeout seconds: %d", int64(streamingTimeout.Seconds()))
	logger.LogDebug(c, "ping interval seconds: %d", int64(pingInterval.Seconds()))

	cleanup := func() {
		cleanupOnce.Do(func() {
			cancel()
			stop()
			if resp.Body != nil {
				_ = resp.Body.Close()
			}

			ticker.Stop()
			if pingTicker != nil {
				pingTicker.Stop()
			}

			wg.Wait()
		})
	}
	// Ensure gin.Context is not returned to Gin's pool while any stream goroutine can still use it.
	defer cleanup()

	scanner.Split(bufio.ScanLines)
	copyCodexSSEHeaders(c, resp)
	SetEventStreamHeaders(c)

	ctx = context.WithValue(ctx, "stop_chan", stopChan)

	// Handle ping data sending with improved error handling
	if pingEnabled && pingTicker != nil {
		wg.Add(1)
		gopool.Go(func() {
			defer func() {
				if r := recover(); r != nil {
					logger.LogError(c, fmt.Sprintf("ping goroutine panic: %v", r))
					info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("ping panic: %v", r))
					stop()
				}
				logger.LogDebug(c, "ping goroutine exited")
				wg.Done()
			}()

			// 添加超时保护，防止 goroutine 无限运行
			maxPingDuration := 30 * time.Minute // 最大 ping 持续时间
			pingTimeout := time.NewTimer(maxPingDuration)
			defer pingTimeout.Stop()

			for {
				select {
				case <-pingTicker.C:
					var err error
					sent := false
					func() {
						writeMutex.Lock()
						defer writeMutex.Unlock()
						if !StreamDataWritten(c) {
							return
						}
						ExtendWriteDeadline(c)
						defer clearWriteDeadline(c)
						sent = true
						err = PingData(c)
					}()
					if !sent {
						continue
					}
					if err != nil {
						logger.LogError(c, "ping data error: "+err.Error())
						if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
							info.MarkDownstreamCancelled()
							info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, requestErr)
						} else {
							// Preserve the observed transport fault even if client_gone
							// already won the legacy diagnostic reason race.
							writeMutex.Lock()
							if info.StreamOutcome().UpstreamFailureStatus == 0 {
								info.MarkUpstreamFailureStatus(http.StatusBadGateway)
							} else {
								info.MarkUpstreamFailure()
							}
							info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPingFail, err)
							writeMutex.Unlock()
						}
						stop()
						return
					}
					logger.LogDebug(c, "ping data sent")
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				case <-c.Request.Context().Done():
					// 监听客户端断开连接
					return
				case <-pingTimeout.C:
					logger.LogError(c, "ping goroutine max duration reached")
					return
				}
			}
		})
	}

	type streamRecord struct {
		data       string
		comment    bool
		errorEvent bool
	}
	dataChan := make(chan streamRecord, 10)
	sr := newStreamResult(info.StreamStatus)

	wg.Add(1)
	gopool.Go(func() {
		defer func() {
			if r := recover(); r != nil {
				logger.LogError(c, fmt.Sprintf("data handler goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("handler panic: %v", r))
			}
			stop()
			wg.Done()
		}()
		var toolTicker *time.Ticker
		var toolTick <-chan time.Time
		defer func() {
			if toolTicker != nil {
				toolTicker.Stop()
			}
		}()
		for {
			var record streamRecord
			var heartbeat, ok bool
			select {
			case record, ok = <-dataChan:
				if !ok {
					return
				}
			case <-toolTick:
				heartbeat = true
			}
			sr.reset()
			sr.ErrorEvent = record.errorEvent
			func() {
				writeMutex.Lock()
				defer writeMutex.Unlock()
				ExtendWriteDeadline(c)
				defer clearWriteDeadline(c)
				if !record.comment && !heartbeat {
					sr.CodexToolPending = false
					dataHandler(record.data, sr)
					return
				}
				if !StreamDataWritten(c) {
					return
				}
				if requestErr := c.Request.Context().Err(); requestErr != nil {
					info.MarkDownstreamCancelled()
					sr.Stop(requestErr)
					return
				}
				wire := ": keep-alive\n\n"
				if heartbeat {
					// Codex times out between decoded SSE events. A comment
					// keeps TCP busy but does not wake its event reader.
					wire = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
				}
				n, err := c.Writer.WriteString(wire)
				if err == nil && n != len(wire) {
					err = io.ErrShortWrite
				}
				if err != nil {
					c.Set("relay_stream_write_failed", true)
				} else {
					err = FlushWriter(c)
				}
				if err != nil {
					if requestErr := c.Request.Context().Err(); requestErr != nil && errors.Is(err, requestErr) {
						info.MarkDownstreamCancelled()
						sr.Stop(requestErr)
					} else {
						info.MarkUpstreamFailureStatus(http.StatusBadGateway)
						sr.Stop(fmt.Errorf("stream heartbeat failed"))
					}
				}
			}()
			if sr.IsStopped() {
				return
			}
			if sr.CodexToolPending && !info.DisablePing && StreamDataWritten(c) {
				if toolTicker == nil {
					toolTicker = time.NewTicker(min(pingInterval, DefaultPingInterval))
					toolTick = toolTicker.C
				}
			} else if toolTicker != nil {
				toolTicker.Stop()
				toolTicker, toolTick = nil, nil
			}
		}
	})

	// Scanner goroutine with improved error handling
	wg.Add(1)
	common.RelayCtxGo(ctx, func() {
		defer func() {
			close(dataChan)
			if r := recover(); r != nil {
				logger.LogError(c, fmt.Sprintf("scanner goroutine panic: %v", r))
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonPanic, fmt.Errorf("scanner panic: %v", r))
			}
			stop()
			logger.LogDebug(c, "scanner goroutine exited")
			wg.Done()
		}()

		var errorEvent bool
		for scanner.Scan() {
			// 检查是否需要停止
			select {
			case <-stopChan:
				return
			case <-ctx.Done():
				return
			default:
			}

			ticker.Reset(streamingTimeout)
			data := scanner.Text()
			if data == "" {
				errorEvent = false
				continue
			}
			if strings.HasPrefix(data, "event:") {
				errorEvent = SSEErrorEvent(data)
				continue
			}
			if strings.HasPrefix(data, ":") {
				select {
				case dataChan <- streamRecord{comment: true}:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
				continue
			}
			logger.LogDebug(c, "stream scanner data: %s", data)
			data, hasDataPrefix := strings.CutPrefix(data, "data:")
			data = strings.TrimSpace(data)
			if !hasDataPrefix && data != "[DONE]" {
				continue
			}
			if data == "" && !errorEvent {
				continue
			}
			if data != "[DONE]" || errorEvent {
				if info.IsFirstResponsePending() && (hasOutput == nil || hasOutput(data)) {
					info.SetFirstResponseTime()
				}
				info.ReceivedResponseCount++

				select {
				case dataChan <- streamRecord{data: data, errorEvent: errorEvent}:
				case <-ctx.Done():
					return
				case <-stopChan:
					return
				}
			} else {
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
				logger.LogDebug(c, "received [DONE], stopping scanner")
				return
			}
		}

		// Closing the upstream body during cleanup must not create a false error.
		if ctx.Err() != nil {
			return
		}
		if err := scanner.Err(); err != nil {
			if err != io.EOF {
				logger.LogError(c, "scanner error: "+err.Error())
				info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonScannerErr, err)
			}
		}
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	})

	// 主循环等待完成或超时
	select {
	case <-ticker.C:
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonTimeout, nil)
	case <-stopChan:
		// EndReason already set by the goroutine that triggered stopChan
	case <-c.Request.Context().Done():
		// 客户端断开：立即 cleanup 关闭上游 resp.Body，解除 scanner 阻塞并让上游停止生成，
		// 避免为已放弃的请求继续消费上游 token。
		info.MarkDownstreamCancelled()
		info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, c.Request.Context().Err())
	}

	cleanup()
	// A callback may confirm queued protocol completion during cancellation
	// cleanup. Readers and callbacks are joined before correcting diagnostics.
	outcome := info.StreamOutcome()
	if sr.done && outcome.UpstreamCompleted && !outcome.UpstreamFailed && !info.StreamStatus.HasErrors() && !c.GetBool("relay_stream_write_failed") {
		info.StreamStatus.CorrectCompletedCancellationAfterJoin()
	}
	if info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		logger.LogInfo(c, fmt.Sprintf("stream ended: %s", info.StreamStatus.Summary()))
	} else {
		logger.LogError(c, fmt.Sprintf("stream ended: %s, received=%d", info.StreamStatus.Summary(), info.ReceivedResponseCount))
	}
}

// CloseStreamOnCancel unblocks a synchronous upstream read on client disconnect.
// Only the closer escapes the request, never the pooled Gin context.
func CloseStreamOnCancel(ctx context.Context, stream io.Closer) func() {
	closeStream := sync.OnceFunc(func() { _ = stream.Close() })
	stop := context.AfterFunc(ctx, closeStream)
	return func() {
		stop()
		closeStream()
	}
}

// InterruptedTextStream accounts only for text already flushed to the client.
// The common settlement path refunds cancellations before the first delivery.
func InterruptedTextStream(c *gin.Context, info *relaycommon.RelayInfo, delivered string, reported *dto.Usage) (*dto.Usage, *types.NewAPIError) {
	var usage *dto.Usage
	if delivered != "" {
		if service.ValidUsage(reported) {
			usage = reported
		} else {
			usage = service.ResponseText2Usage(c, delivered, info.UpstreamModelName, info.GetEstimatePromptTokens())
		}
	}
	if requestContextDone(c) {
		if usage == nil {
			info.MarkCancelledWithoutBillableOutput()
		} else {
			info.MarkDownstreamCancelled()
		}
		return usage, nil
	}
	return nil, info.MarkResponseFailure("stream_error", usage)
}
