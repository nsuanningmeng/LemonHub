package riskgate

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/gin-gonic/gin"
)

// High-frequency denials use exact counters and at most one representative
// metadata record per process, site, account, reason and minute.
func (r *request) limited(c *gin.Context, reason string) {
	if r.reviewDisabled {
		return
	}
	m := metrics(r.site)
	now := time.Now()
	bucket := now.Unix() / 60
	key := limitSample{r.user, reason}
	m.mu.Lock()
	if m.bucket != bucket {
		m.bucket = bucket
		m.sampled = make(map[limitSample]bool)
	}
	first := !m.sampled[key] && len(m.sampled) < 1024
	if first {
		m.sampled[key] = true
	}
	m.mu.Unlock()
	if !first {
		return
	}
	e := riskcfg.Event{SiteID: r.site, UserID: r.user, Username: common.GetContextKeyString(c, constant.ContextKeyUserName),
		RequestID: r.id, Path: c.Request.URL.Path, ChannelID: c.GetInt("channel_id"), Model: r.model,
		Result: "account_limit", Reason: reason, StartedAt: now.UnixMilli(), DecidedAt: now.UnixMilli()}
	if !r.admitted.IsZero() {
		e.AdmittedAt = r.admitted.UnixMilli()
	}
	saveMetadata(e, riskcfg.Config{})
}

type limitSample struct {
	user   int
	reason string
}

// UpstreamOutcome consumes only structured provider signals. Never store a
// provider message (it may echo user text) or infer a violation from status.
func UpstreamOutcome(c *gin.Context, failed bool, code string) {
	r := current(c)
	if r == nil || r.last == nil || r.last.event.SentAt == 0 {
		return
	}
	if failed {
		metrics(r.site).inc("upstream_errors")
	}
	if r.reviewDisabled {
		return
	}
	signal := common.GetContextKeyString(c, constant.ContextKeyAdminRejectReason)
	switch {
	case code == "content_policy_violation" || code == "content_filter" || code == "safety_violation":
		signal = code
	case signal == "openai_finish_reason=content_filter" || signal == "claude_stop_reason=refusal":
	case strings.HasPrefix(signal, "gemini_block_reason="):
		signal = "gemini_block_reason"
	default:
		return
	}
	e := r.last.event
	e.RequestID += ":upstream"
	e.Result, e.Reason = "upstream", signal
	e.Details = riskcfg.Result{}
	e.Direction, e.Node = "", ""
	e.DecidedAt = time.Now().UnixMilli()
	saveMetadata(e, riskcfg.Config{})
}
