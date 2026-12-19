package controller

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Hold the worker stationary so admission and release are deterministic.
func setupCaptureQueue(t *testing.T, byteLimit int64, streams int32) *behaviorQueue {
	t.Helper()
	q := newBehaviorQueue()
	q.budget = &behaviorBudget{maxBytes: byteLimit, maxStreams: streams}
	old := capabilityRuntime.observer.Swap(q)
	t.Cleanup(func() {
		q.stop()
		capabilityRuntime.observer.Store(old)
	})
	return q
}

type captureFaultWriter struct {
	gin.ResponseWriter
	deadline    time.Time
	flushErr    error
	shortWrite  bool
	statusPanic bool
}

func (w *captureFaultWriter) SetWriteDeadline(t time.Time) error {
	w.deadline = t
	return nil
}

func (w *captureFaultWriter) FlushError() error {
	w.ResponseWriter.Flush()
	return w.flushErr
}

func (w *captureFaultWriter) WriteString(s string) (int, error) {
	if w.shortWrite && s != "" {
		n, _ := w.ResponseWriter.WriteString(s[:1])
		return n, io.ErrShortWrite
	}
	return w.ResponseWriter.WriteString(s)
}

func (w *captureFaultWriter) Status() int {
	if w.statusPanic {
		panic("status unavailable")
	}
	return w.ResponseWriter.Status()
}

const captureChatRequest = `{"messages":[{"role":"system","content":"Always respond in JSON."},{"role":"user","content":"red"}]}`

func TestCapabilityCapturePreservesWriterAndExcludesIncompleteDelivery(t *testing.T) {
	for _, fault := range []string{"short write", "failed flush", "status unavailable"} {
		t.Run(fault, func(t *testing.T) {
			q := setupCaptureQueue(t, 4096, 1)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			downstream := &captureFaultWriter{ResponseWriter: c.Writer}
			c.Writer = downstream
			info := &relaycommon.RelayInfo{}
			w := startCapabilityCapture(c, info, &model.ChannelCapability{Protocol: "chat"})
			require.NotNil(t, w)
			info.CapabilityWire([]byte(captureChatRequest))
			require.Len(t, q.analysis, 1)
			(<-q.analysis).analyze()
			ctl := http.NewResponseController(c.Writer)
			deadline := time.Unix(1740000000, 0)
			require.NoError(t, ctl.SetWriteDeadline(deadline))
			assert.Equal(t, deadline, downstream.deadline)
			n, err := c.Writer.Write([]byte("first"))
			require.NoError(t, err)
			assert.Equal(t, 5, n)
			require.NoError(t, ctl.Flush())
			assert.True(t, rec.Flushed)
			assert.Equal(t, "first", rec.Body.String(), "do not buffer client data while waiting to score a stream")
			downstream.shortWrite = fault == "short write"
			n, err = c.Writer.WriteString(" next")
			if downstream.shortWrite {
				require.ErrorIs(t, err, io.ErrShortWrite)
				assert.Equal(t, 1, n)
				assert.Equal(t, "first ", rec.Body.String())
			} else {
				require.NoError(t, err)
				assert.Equal(t, 5, n)
				assert.Equal(t, "first next", rec.Body.String())
			}
			if fault == "failed flush" {
				downstream.flushErr = errors.New("disconnected")
				require.ErrorIs(t, ctl.Flush(), downstream.flushErr)
			}
			downstream.statusPanic = fault == "status unavailable"
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info.CapabilityProtocol = "chat"
			assert.Nil(t, successfulCapabilityProtocol(c, info, "chat", "relay"))
			assert.False(t, w.submit(c, info, service.CapabilityObservation{Reported: 32}))
			w.release(c, info)
			assert.Same(t, downstream, c.Writer)
			assert.Nil(t, info.CapabilityWire)
			assert.Empty(t, q.analysis)
		})
	}
}

func TestCapabilityCaptureByteBudgetCoversQueuedAndLiveData(t *testing.T) {
	q := setupCaptureQueue(t, 4096, 1)
	req := make([]byte, len(captureChatRequest), 3000)
	copy(req, captureChatRequest)
	profile := &model.ChannelCapability{Protocol: "chat"}
	info := &relaycommon.RelayInfo{}
	answer := `{"choices":[{"index":0,"message":{"role":"assistant","content":"{}"},"finish_reason":"stop"}]}`
	payload := answer + strings.Repeat(" ", 2048-len(answer))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	// This short request retains a 3 KB buffer. A 2 KB response cannot fit
	// alongside it, even after the stream slot is returned.
	w := startCapabilityCapture(c, info, profile)
	require.NotNil(t, w)
	info.CapabilityWire(req)
	n, err := c.Writer.WriteString(payload)
	require.NoError(t, err)
	assert.Equal(t, len(payload), n)
	assert.Equal(t, payload, rec.Body.String())
	assert.False(t, w.submit(c, info, service.CapabilityObservation{Reported: 32}))
	w.release(c, info)
	require.Len(t, q.analysis, 1)
	(<-q.analysis).analyze()

	w = startCapabilityCapture(c, info, profile)
	require.NotNil(t, w)
	body, closer, err := info.NewObservedJSONBody(req)
	require.NoError(t, err)
	wire, err := io.ReadAll(body)
	require.NoError(t, err)
	assert.Equal(t, req, wire)
	require.NoError(t, closer.Close())
	// The worker can analyze the same immutable bytes after storage closes.
	require.Len(t, q.analysis, 1)
	(<-q.analysis).analyze()
	scratch := []byte(payload)
	_, err = c.Writer.Write(scratch)
	require.NoError(t, err)
	clear(scratch) // Response writers may reuse this buffer immediately.
	require.True(t, w.submit(c, info, service.CapabilityObservation{Reported: 32}))
	w.release(c, info)

	w = startCapabilityCapture(c, info, profile)
	require.NotNil(t, w)
	info.CapabilityWire(req)
	w.release(c, info)
	require.Len(t, q.analysis, 1, "the pending answer still holds its reservation")
	(<-q.analysis).analyze()
	require.Len(t, q.events, 1)
	sample := (<-q.events).Behavior
	require.NotNil(t, sample)
	assert.False(t, sample.Skipped)
	assert.Empty(t, sample.Failure)
	w = startCapabilityCapture(c, info, profile)
	require.NotNil(t, w)
	info.CapabilityWire(req)
	w.release(c, info)
	require.Len(t, q.analysis, 1, "draining the answer admits another request")
	(<-q.analysis).analyze()
}

func TestCapabilityCaptureBusyWorkerLeavesRequestsUntouched(t *testing.T) {
	q := setupCaptureQueue(t, 4096, 3)
	q.analysis = make(chan behaviorWork, 1)
	profile := &model.ChannelCapability{Protocol: "chat"}
	rec := httptest.NewRecorder()
	first, _ := gin.CreateTestContext(rec)
	firstInfo := &relaycommon.RelayInfo{}
	w := startCapabilityCapture(first, firstInfo, profile)
	require.NotNil(t, w)
	firstInfo.CapabilityWire([]byte(captureChatRequest))
	require.Len(t, q.analysis, 1)

	second, _ := gin.CreateTestContext(httptest.NewRecorder())
	secondInfo := &relaycommon.RelayInfo{}
	writer := second.Writer
	assert.Nil(t, startCapabilityCapture(second, secondInfo, profile))
	assert.Same(t, writer, second.Writer)
	assert.Nil(t, secondInfo.CapabilityWire)

	_, err := first.Writer.WriteString("delivered")
	require.NoError(t, err)
	assert.Equal(t, "delivered", rec.Body.String())
	assert.False(t, w.submit(first, firstInfo, service.CapabilityObservation{Reported: 32}))
	w.release(first, firstInfo)
	(<-q.analysis).analyze()
	fresh := startCapabilityCapture(second, secondInfo, profile)
	require.NotNil(t, fresh)
	fresh.release(second, secondInfo)
}

func TestCapabilityCaptureDropsIneligibleAndRetiredStreams(t *testing.T) {
	q := setupCaptureQueue(t, 1<<20, 1)
	profile := &model.ChannelCapability{Protocol: "chat"}
	info := &relaycommon.RelayInfo{}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	for _, tc := range []struct{ request, reply, model string }{
		{`{"messages":[{"role":"user","content":"Always respond in JSON."}]}`, "user text is not a system rule", "gpt-4o"},
		{captureChatRequest, strings.Repeat("x", 129<<10), "gpt-4o"},
		{captureChatRequest, "complete response", strings.Repeat("x", 4096)},
	} {
		info.ChannelMeta = &relaycommon.ChannelMeta{UpstreamModelName: tc.model}
		w := startCapabilityCapture(c, info, profile)
		require.NotNil(t, w)
		info.CapabilityWire([]byte(tc.request))
		require.Len(t, q.analysis, 1)
		(<-q.analysis).analyze()
		n, err := c.Writer.Write([]byte(tc.reply))
		require.NoError(t, err)
		assert.Equal(t, len(tc.reply), n)
		assert.Equal(t, tc.reply, rec.Body.String())
		assert.False(t, w.submit(c, info, service.CapabilityObservation{Reported: 32}))
		w.release(c, info)
		rec.Body.Reset()
	}

	info.ChannelMeta = nil
	old := startCapabilityCapture(c, info, profile)
	require.NotNil(t, old)
	info.CapabilityWire([]byte(captureChatRequest))
	q.stop()
	require.Len(t, q.analysis, 1)
	(<-q.analysis).analyze()
	next := newBehaviorQueue()
	next.budget = q.budget
	capabilityRuntime.observer.Store(next)
	other, _ := gin.CreateTestContext(httptest.NewRecorder())
	otherInfo := &relaycommon.RelayInfo{}
	require.Nil(t, startCapabilityCapture(other, otherInfo, profile), "the live stream still occupies its slot")
	_, err := c.Writer.WriteString("finished")
	require.NoError(t, err)
	assert.Equal(t, "finished", rec.Body.String())
	assert.False(t, old.submit(c, info, service.CapabilityObservation{Reported: 32}))
	old.release(c, info)
	assert.Empty(t, next.analysis, "a restarted worker must not receive an orphaned response")
	fresh := startCapabilityCapture(other, otherInfo, profile)
	require.NotNil(t, fresh)
	fresh.release(other, otherInfo)
}
