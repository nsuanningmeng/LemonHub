package helper

import (
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type streamDeadlineWriter struct {
	*errorStreamWriter
	armed       atomic.Bool
	unprotected bool
	ping        chan struct{}
}

func (w *streamDeadlineWriter) SetWriteDeadline(deadline time.Time) error {
	w.armed.Store(!deadline.IsZero())
	return nil
}

func (w *streamDeadlineWriter) Write(p []byte) (int, error) {
	if !w.armed.Load() {
		w.unprotected = true
	}
	if string(p) == ": PING\n\n" {
		w.ping <- struct{}{}
	}
	return w.errorStreamWriter.Write(p)
}

func (w *streamDeadlineWriter) Flush() {
	if !w.armed.Load() {
		w.unprotected = true
	}
	w.errorStreamWriter.Flush()
}

func TestStreamWriteDeadlineClearsWhileWaitingForUpstream(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	enabled, interval := settings.PingIntervalEnabled, settings.PingIntervalSeconds
	settings.PingIntervalEnabled, settings.PingIntervalSeconds = true, 1
	t.Cleanup(func() { settings.PingIntervalEnabled, settings.PingIntervalSeconds = enabled, interval })

	synctest.Test(t, func(t *testing.T) {
		w := &streamDeadlineWriter{errorStreamWriter: &errorStreamWriter{header: make(http.Header)}, ping: make(chan struct{}, 1)}
		c := writerContext(w)
		reader, upstream := io.Pipe()
		defer upstream.Close()
		info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}}
		done := make(chan struct{})
		go func() {
			defer close(done)
			StreamScannerHandler(c, &http.Response{Body: reader}, info, func(data string, sr *StreamResult) {
				if data == "buffered" {
					return
				}
				if err := StringData(c, data); err != nil {
					sr.Stop(err)
				}
			})
		}()

		// An armed HTTP/2 write timer resets even an idle stream. Check
		// between events while the scanner is still blocked on its reader.
		for _, frame := range []string{"data: ready", "data: buffered", ": upstream heartbeat"} {
			_, err := io.WriteString(upstream, frame+"\n\n")
			require.NoError(t, err)
			synctest.Wait()
			assert.False(t, w.armed.Load(), "deadline leaked after %s", frame)
		}
		select {
		case <-w.ping:
			synctest.Wait()
			assert.False(t, w.armed.Load(), "deadline leaked after ping")
		case <-done:
			t.Fatal("stream stopped before ping")
		}
		_, err := io.WriteString(upstream, "data: [DONE]\n\n")
		require.NoError(t, err)
		<-done
		assert.False(t, w.unprotected, "writes and flushes need a live deadline")
		assert.Equal(t, "data: ready\n\n: keep-alive\n\n: PING\n\n", string(w.body))
		assert.Equal(t, 3, w.flushes)
		assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason)
	})
}
