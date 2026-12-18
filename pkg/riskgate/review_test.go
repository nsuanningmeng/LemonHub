package riskgate

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestToolProbeWaitPreservesRemainingReviewBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		r := &request{active: true, deadline: time.Now().Add(3 * time.Second)}
		c.Set(requestKey, r)
		time.Sleep(time.Second) // Pre-billing review consumed one second.
		start := time.Now()
		time.Sleep(5 * time.Second)
		ExcludeToolProbeWait(c, start)
		require.Equal(t, 2*time.Second, time.Until(r.deadline))

		time.Sleep(2 * time.Second)
		start = time.Now()
		time.Sleep(time.Second)
		ExcludeToolProbeWait(c, start)
		require.Equal(t, -time.Second, time.Until(r.deadline), "retry cannot reopen an exhausted review")
	})
}

func TestReplayLengthBounds(t *testing.T) {
	body := strings.Repeat(" test", 1_000_000)
	n := int64(len(body))
	for _, length := range []int64{0, n} {
		got, err := readReplay(strings.NewReader(body), length, n)
		require.NoError(t, err)
		require.Equal(t, body, string(got))
	}
	for _, size := range []int64{-1, n - 1, n + 1} {
		_, err := readReplay(strings.NewReader(body), size, n)
		require.Error(t, err)
	}
	broken := io.MultiReader(strings.NewReader("tool"), iotest.ErrReader(io.ErrUnexpectedEOF))
	_, err := readReplay(broken, 4, 4)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	_, err = readReplay(strings.NewReader("tool"), 5, 5)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	_, err = readReplay(strings.NewReader("tools"), 0, 4)
	require.ErrorIs(t, err, http.ErrContentLength)
}

func TestReplayRequiresCompleteCoverage(t *testing.T) {
	original := []byte(`{"model":"a","input":"continue"}`)
	input, gap, err := extract(t.Context(), original)
	require.NoError(t, err)
	require.Empty(t, gap)
	d := decision{event: riskcfg.Event{Result: "pass"}, digest: sha256.Sum256([]byte(input))}
	for _, tc := range []struct {
		body  string
		reuse bool
	}{
		{`{"model":"b","input":"continue"}`, true},
		{`{"previous_response_id":"external","input":"continue"}`, false},
		{`{"input":"continue","instructions":"injected"}`, false},
		{`{"input":"new text"}`, false},
	} {
		wire, gap, err := extract(t.Context(), []byte(tc.body))
		require.NoError(t, err)
		require.Equal(t, tc.reuse, d.covers(sha256.Sum256([]byte(wire)), gap))
	}
	for _, result := range []string{"timeout", "fault", "off", "exempt", "block"} {
		d.event.Result = result
		require.False(t, d.covers(d.digest, ""))
	}
}

func TestBusinessFailureMetricsPreserveClientError(t *testing.T) {
	const site = 740004
	defer sites.Delete(site)
	for i, stage := range []string{"limits", "acquire", "billing_lease", "billing_auth", "send_lease", "send_auth"} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req := &request{site: site}
		req.businessError(c, stage)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		var reply map[string]map[string]json.RawMessage
		require.NoError(t, common.Unmarshal(w.Body.Bytes(), &reply))
		require.JSONEq(t, `"account_admission_unavailable"`, string(reply["error"]["code"]))
		counts := Stats(site)
		require.EqualValues(t, 1, counts["business_error_"+stage])
		require.EqualValues(t, i+1, counts["business_error"])
		require.Zero(t, counts["rate_limited"]+counts["concurrency_limited"]+counts["sent"])
	}
}
