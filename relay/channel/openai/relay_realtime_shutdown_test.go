package openai

import (
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func realtimeShutdownWebsocketPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	type upgradeResult struct {
		conn *websocket.Conn
		err  error
	}
	accepted := make(chan upgradeResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		accepted <- upgradeResult{conn: conn, err: err}
	}))
	t.Cleanup(server.Close)
	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })
	var peer *websocket.Conn
	select {
	case result := <-accepted:
		require.NoError(t, result.err)
		peer = result.conn
	case <-time.After(2 * time.Second):
		t.Fatal("websocket upgrade did not finish")
	}
	t.Cleanup(func() { _ = peer.Close() })
	return client, peer
}

func TestRealtimeDisconnectWaitsForReaderBillingAndClosesPeer(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "realtime.db")), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
	savedDB, savedLogDB := model.DB, model.LOG_DB
	savedRedis, savedBatch := common.RedisEnabled, common.BatchUpdateEnabled
	savedDatabaseType, savedLogDatabaseType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB = db
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = savedDB, savedLogDB
		common.RedisEnabled, common.BatchUpdateEnabled = savedRedis, savedBatch
		common.SetDatabaseTypes(savedDatabaseType, savedLogDatabaseType)
		assert.NoError(t, sqlDB.Close())
	})
	// The normal startup also initializes quoted SQL column names used when
	// realtime billing loads its token. Reuse that initialization for this DB.
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	savedModelRatio := ratio_setting.ModelRatio2JSONString()
	savedGroupRatio := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() {
		assert.NoError(t, ratio_setting.UpdateModelRatioByJSONString(savedModelRatio))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(savedGroupRatio))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"test-realtime-shutdown":1}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"test-realtime-shutdown":1}`))
	require.NoError(t, db.Create(&model.User{Id: 15101, Username: "realtime_shutdown", Quota: 100}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 15102, UserId: 15101, Key: "realtime-shutdown-key", RemainQuota: 100}).Error)

	client, clientRelay := realtimeShutdownWebsocketPair(t)
	targetRelay, upstream := realtimeShutdownWebsocketPair(t)
	enteredBilling := make(chan struct{})
	releaseBilling := make(chan struct{})
	var blockOnce, releaseOnce sync.Once
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:block_realtime_billing", func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			blockOnce.Do(func() {
				close(enteredBilling)
				<-releaseBilling
			})
		}
	}))

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	info := &relaycommon.RelayInfo{
		UserId:          15101,
		TokenId:         15102,
		TokenKey:        "realtime-shutdown-key",
		OriginModelName: "test-realtime-shutdown",
		UsingGroup:      "test-realtime-shutdown",
		UserGroup:       "test-realtime-shutdown",
		ClientWs:        clientRelay,
		TargetWs:        targetRelay,
	}
	type handlerResult struct {
		err   *types.NewAPIError
		usage *dto.RealtimeUsage
	}
	results := make(chan handlerResult, 1)
	finished := make(chan struct{})
	go func() {
		err, usage := OpenaiRealtimeHandler(c, info)
		results <- handlerResult{err: err, usage: usage}
		close(finished)
	}()
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(releaseBilling) })
		_ = client.Close()
		_ = upstream.Close()
		_ = clientRelay.Close()
		_ = targetRelay.Close()
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Error("realtime handler did not finish cleanup")
		}
	})

	body, err := common.Marshal(dto.RealtimeEvent{
		Type: dto.RealtimeEventTypeResponseDone,
		Response: &dto.RealtimeResponse{Usage: &dto.RealtimeUsage{
			TotalTokens: 10,
			InputTokens: 10,
			InputTokenDetails: dto.InputTokenDetails{
				TextTokens: 10,
			},
		}},
	})
	require.NoError(t, err)
	require.NoError(t, upstream.WriteMessage(websocket.TextMessage, body))
	select {
	case <-enteredBilling:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream usage did not reach billing")
	}

	require.NoError(t, client.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second)))
	require.NoError(t, client.Close())
	require.NoError(t, upstream.SetReadDeadline(time.Now().Add(2*time.Second)))
	_, _, err = upstream.ReadMessage()
	require.Error(t, err, "disconnect must close the other socket while its reader is settling usage")
	if netErr, ok := err.(interface{ Timeout() bool }); ok {
		require.False(t, netErr.Timeout(), "handler left the upstream socket open")
	}
	select {
	case <-finished:
		t.Fatal("handler returned before its reader finished billing")
	default:
	}
	releaseOnce.Do(func() { close(releaseBilling) })
	select {
	case <-finished:
	case <-time.After(2 * time.Second):
		t.Fatal("handler failed to finish after billing completed")
	}
	result := <-results
	require.Nil(t, result.err)
	require.NotNil(t, result.usage)
	assert.Equal(t, 10, result.usage.TotalTokens)
	var user model.User
	var token model.Token
	require.NoError(t, db.First(&user, 15101).Error)
	require.NoError(t, db.First(&token, 15102).Error)
	assert.Equal(t, 90, user.Quota, "usage must be charged exactly once across disconnect")
	assert.Equal(t, 90, token.RemainQuota)
	assert.Equal(t, 10, token.UsedQuota)
}

type realtimeReservation struct {
	relaycommon.BillingSettler
	targets []int
}

func (r *realtimeReservation) ReserveBeforeSubmit(target int) error {
	r.targets = append(r.targets, target)
	if target > 20 {
		return errors.New("insufficient balance")
	}
	return nil
}

func TestRealtimeRejectedReservationDoesNotReplayCompletedUsage(t *testing.T) {
	client, downstream := realtimeShutdownWebsocketPair(t)
	target, upstream := realtimeShutdownWebsocketPair(t)
	billing := &realtimeReservation{}
	info := &relaycommon.RelayInfo{
		ClientWs: downstream, TargetWs: target, Billing: billing, OriginModelName: "realtime-test",
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"},
		PriceData:   hosttypes.PriceData{ModelRatio: 1, GroupRatioInfo: hosttypes.GroupRatioInfo{GroupRatio: 1}},
	}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
	finished := make(chan *dto.RealtimeUsage, 1)
	go func() {
		_, usage := OpenaiRealtimeHandler(ctx, info)
		finished <- usage
	}()
	require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
	for _, n := range []int{10, 15} {
		event := dto.RealtimeEvent{
			Type: dto.RealtimeEventTypeResponseDone,
			Response: &dto.RealtimeResponse{Usage: &dto.RealtimeUsage{
				TotalTokens: n, InputTokens: n, InputTokenDetails: dto.InputTokenDetails{TextTokens: n},
			}},
		}
		body, err := common.Marshal(event)
		require.NoError(t, err)
		require.NoError(t, upstream.WriteMessage(websocket.TextMessage, body))
		if n == 10 {
			_, _, err = client.ReadMessage()
			require.NoError(t, err)
		}
	}
	select {
	case usage := <-finished:
		require.NotNil(t, usage)
		assert.Equal(t, []int{10, 25}, billing.targets)
		assert.Equal(t, 25, usage.TotalTokens)
		assert.Equal(t, 25, usage.InputTokenDetails.TextTokens)
	case <-time.After(5 * time.Second):
		t.Fatal("realtime handler did not terminate after the reservation failed")
	}
}

func TestRealtimeMalformedUsagePreservesEarlierConsumption(t *testing.T) {
	total := dto.RealtimeUsage{TotalTokens: 15, InputTokens: 15, InputTokenDetails: dto.InputTokenDetails{TextTokens: 15}}
	previous := total
	for _, count := range []int{-1, math.MaxInt} {
		event := dto.RealtimeUsage{TotalTokens: 1, InputTokens: 1, InputTokenDetails: dto.InputTokenDetails{TextTokens: count}}
		require.Error(t, preConsumeUsage(nil, &relaycommon.RelayInfo{}, &event, &total))
		assert.Equal(t, previous, total)
	}
}

func TestRealtimeDisconnectOnlyBillsStartedTurns(t *testing.T) {
	for _, tc := range []struct {
		name    string
		started bool
	}{
		{"session instructions only", false},
		{"interrupted after first delta", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, clientRelay := realtimeShutdownWebsocketPair(t)
			targetRelay, upstream := realtimeShutdownWebsocketPair(t)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, "/v1/realtime", nil)
			info := &relaycommon.RelayInfo{
				ClientWs: clientRelay, TargetWs: targetRelay, OriginModelName: "realtime-test",
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"},
			}
			info.PriceData.UsePrice = true
			info.PriceData.ModelPrice = 0.001
			result := make(chan *dto.RealtimeUsage, 1)
			go func() {
				_, usage := OpenaiRealtimeHandler(c, info)
				result <- usage
			}()
			require.NoError(t, client.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.update","session":{"instructions":"Give short answers."}}`)))
			require.NoError(t, upstream.SetReadDeadline(time.Now().Add(2*time.Second)))
			_, _, err := upstream.ReadMessage()
			require.NoError(t, err)
			if tc.started {
				require.NoError(t, upstream.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.audio_transcript.delta","delta":"Good morning."}`)))
				require.NoError(t, client.SetReadDeadline(time.Now().Add(2*time.Second)))
				_, _, err = client.ReadMessage()
				require.NoError(t, err)
			}
			require.NoError(t, client.Close())
			select {
			case usage := <-result:
				require.NotNil(t, usage)
				if tc.started {
					assert.Positive(t, usage.InputTokens)
					assert.Positive(t, usage.OutputTokens)
					assert.Equal(t, usage.InputTokens+usage.OutputTokens, usage.TotalTokens)
				} else {
					assert.Equal(t, dto.RealtimeUsage{}, *usage)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("realtime handler did not close")
			}
		})
	}
}

func TestRealtimeDoneWithEmptyUsageKeepsLocalEstimate(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"}}
	pending := realtimeUsageTracker{local: dto.RealtimeUsage{TotalTokens: 7, InputTokens: 3, OutputTokens: 4}, responseStarted: true}
	done := &dto.RealtimeEvent{Type: dto.RealtimeEventTypeResponseDone, Response: &dto.RealtimeResponse{Usage: &dto.RealtimeUsage{}}}
	turn, err := pending.observe(info, *done, false)
	require.NoError(t, err)
	require.NotNil(t, turn)
	assert.Equal(t, 7, turn.TotalTokens)
	assert.Equal(t, 3, turn.InputTokens)
	assert.Equal(t, 4, turn.OutputTokens)
	assert.Zero(t, pending.local.TotalTokens)
	assert.False(t, pending.responseStarted)
}

func TestRealtimeUsageFillsMissingCountersBeforeAccumulation(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	info.PriceData.FreeModel = true
	var total dto.RealtimeUsage
	first := dto.RealtimeUsage{InputTokens: 12, OutputTokens: 5, InputTokenDetails: dto.InputTokenDetails{AudioTokens: 3}}
	require.NoError(t, preConsumeUsage(nil, info, &first, &total))
	second := dto.RealtimeUsage{InputTokenDetails: dto.InputTokenDetails{TextTokens: 4}, OutputTokenDetails: dto.OutputTokenDetails{AudioTokens: 7}}
	require.NoError(t, preConsumeUsage(nil, info, &second, &total))
	assert.Equal(t, 28, total.TotalTokens)
	assert.Equal(t, 16, total.InputTokens)
	assert.Equal(t, 12, total.OutputTokens)
	assert.Equal(t, 13, total.InputTokenDetails.TextTokens)
	assert.Equal(t, 3, total.InputTokenDetails.AudioTokens)
	assert.Equal(t, 5, total.OutputTokenDetails.TextTokens)
	assert.Equal(t, 7, total.OutputTokenDetails.AudioTokens)
	for _, invalid := range []dto.RealtimeUsage{
		{InputTokens: math.MaxInt, OutputTokens: 1},
		{InputTokenDetails: dto.InputTokenDetails{AudioTokens: 1, TextTokens: math.MaxInt}},
		{InputTokens: -1},
		{InputTokens: 3, OutputTokens: 4, TotalTokens: 6},
		{InputTokens: 3, InputTokenDetails: dto.InputTokenDetails{TextTokens: 3, AudioTokens: 2}},
	} {
		require.Error(t, preConsumeUsage(nil, info, &invalid, &total))
		assert.Equal(t, 28, total.TotalTokens)
	}
}

func TestRealtimeEstimatedTurnCountsInputAndOutputOnce(t *testing.T) {
	for _, tc := range []struct{ input, output string }{
		{"conversation.item.created", "response.text.delta"},
		{"conversation.item.added", "response.output_text.delta"},
	} {
		t.Run(tc.output, func(t *testing.T) {
			info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"}}
			input := dto.RealtimeItem{Type: "message", Role: "user", Content: []dto.RealtimeContent{{Type: "input_text", Text: "Please give me a brief answer."}}}
			var pending realtimeUsageTracker
			_, err := pending.observe(info, dto.RealtimeEvent{Type: "conversation.item.create", Item: &input}, true)
			require.NoError(t, err)
			_, err = pending.observe(info, dto.RealtimeEvent{Type: tc.input, Item: &input}, false)
			require.NoError(t, err)
			answer := "This is a short response."
			_, err = pending.observe(info, dto.RealtimeEvent{Type: tc.output, Delta: answer}, false)
			require.NoError(t, err)
			turn, err := pending.observe(info, dto.RealtimeEvent{Type: "response.done"}, false)
			require.NoError(t, err)
			require.NotNil(t, turn)
			expectedInput := service.CountTextToken(input.Content[0].Text, info.UpstreamModelName)
			expectedOutput := service.CountTextToken(answer, info.UpstreamModelName)
			require.Positive(t, expectedInput)
			require.Positive(t, expectedOutput)
			assert.Equal(t, expectedInput, turn.InputTokenDetails.TextTokens)
			assert.Equal(t, expectedOutput, turn.OutputTokenDetails.TextTokens)
			assert.Equal(t, expectedInput+expectedOutput, turn.TotalTokens)
			assert.Zero(t, pending.local.TotalTokens)
		})
	}
}

func TestRealtimeOutputAudioDeltaBeforeDisconnect(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"}, OutputAudioFormat: "pcm16"}
	var pending realtimeUsageTracker
	audio := base64.StdEncoding.EncodeToString(make([]byte, 48000))
	_, err := pending.observe(info, dto.RealtimeEvent{Type: "response.output_audio.delta", Delta: audio}, false)
	require.NoError(t, err)
	require.True(t, pending.responseStarted)
	assert.Equal(t, 13, pending.local.OutputTokenDetails.AudioTokens)
	assert.Equal(t, 13, pending.local.TotalTokens)
}

func TestRealtimeReportedUsageReplacesLocalEstimate(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "realtime-test"}}
	for _, tc := range []struct {
		name                                   string
		usage                                  dto.RealtimeUsage
		input, output, inputAudio, outputAudio int
	}{
		{"only total", dto.RealtimeUsage{TotalTokens: 12}, 8, 4, 2, 1},
		{"total below estimated output", dto.RealtimeUsage{TotalTokens: 3}, 0, 3, 0, 1},
		{"reported counts win", dto.RealtimeUsage{TotalTokens: 9, InputTokens: 8, OutputTokens: 1}, 8, 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending := realtimeUsageTracker{local: dto.RealtimeUsage{
				TotalTokens: 9, InputTokens: 5, OutputTokens: 4,
				InputTokenDetails:  dto.InputTokenDetails{TextTokens: 3, AudioTokens: 2},
				OutputTokenDetails: dto.OutputTokenDetails{TextTokens: 3, AudioTokens: 1},
			}, responseStarted: true}
			turn, err := pending.observe(info, dto.RealtimeEvent{Type: "response.done", Response: &dto.RealtimeResponse{Usage: &tc.usage}}, false)
			require.NoError(t, err)
			require.NotNil(t, turn)
			assert.Equal(t, tc.usage.TotalTokens, turn.TotalTokens)
			assert.Equal(t, tc.input, turn.InputTokens)
			assert.Equal(t, tc.output, turn.OutputTokens)
			assert.Equal(t, tc.inputAudio, turn.InputTokenDetails.AudioTokens)
			assert.Equal(t, tc.outputAudio, turn.OutputTokenDetails.AudioTokens)
			assert.Zero(t, pending.local.TotalTokens)
		})
	}
}

func TestRealtimeFailedTurnWithoutReportedUsageDiscardsUnansweredInput(t *testing.T) {
	info := &relaycommon.RelayInfo{}
	pending := realtimeUsageTracker{local: dto.RealtimeUsage{InputTokens: 8, TotalTokens: 8}, responseStarted: true}
	usage, err := pending.observe(info, dto.RealtimeEvent{Type: "response.done", Response: &dto.RealtimeResponse{Status: "failed", Usage: &dto.RealtimeUsage{}}}, false)
	require.NoError(t, err)
	assert.Nil(t, usage)
	assert.Zero(t, pending.local.TotalTokens)
	assert.False(t, pending.responseStarted)
}
