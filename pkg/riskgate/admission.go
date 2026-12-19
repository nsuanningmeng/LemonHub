// Package riskgate is the sole owner of the content decision on a relay.
// Background workers cannot access Gin, send an upstream request or settle it.
package riskgate

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/gin-gonic/gin"
)

const requestKey = "lemonhub.risk.request"
const businessTimeout = 500 * time.Millisecond

type request struct {
	site, user     int
	id             string
	limits         riskcfg.Limits
	business       *risklimit.Lease
	admitted       time.Time
	reviewStarted  time.Time
	deadline       time.Time
	model          string
	active         bool
	reviewDisabled bool
	rejected       bool
	retry          bool
	last           *decision
	delivery       *delivery
}
type decision struct {
	event     riskcfg.Event
	cfg       riskcfg.Config
	digest    [32]byte
	persisted bool
	delivery  *delivery
}

func current(c *gin.Context) *request {
	if c == nil {
		return nil
	}
	value, _ := c.Get(requestKey)
	r, _ := value.(*request)
	return r
}

// Admission is installed after authentication, before model selection/body reads.
func Admission(c *gin.Context) {
	entry := time.Now()
	// Session authentication leaves this unset if the account's site could
	// not be resolved. Defaulting to site zero would apply another tenant's
	// policy before the final authorization check.
	value, _ := c.Get("operator_site_id")
	site, resolved := value.(int)
	r := &request{site: site, user: c.GetInt("id"), id: c.GetString(common.RequestIdKey)}
	c.Set(requestKey, r)
	if !resolved || r.site < 0 || r.user <= 0 {
		r.reject(c, riskcfg.Template{Status: 503, Code: "account_admission_unavailable", Type: "server_error", Message: "Account admission unavailable"})
		return
	}
	if r.id == "" {
		r.id = common.NewRequestId()
	}
	m := metrics(r.site)
	m.inc("total")
	ctx, cancel := context.WithTimeout(c.Request.Context(), businessTimeout)
	defer cancel()
	var err error
	stage := "limits"
	r.limits, _, r.reviewDisabled, err = model.GetRiskAdmission(ctx, r.site, r.user, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	if err == nil {
		stage = "acquire"
		r.business, err = risklimit.Acquire(ctx, r.site, r.user, r.id, r.limits, false)
	}
	if err != nil {
		if !r.accountError(c, err) {
			r.businessError(c, stage)
		}
		return
	}
	defer r.business.Release()
	if ctx.Err() != nil {
		r.businessError(c, "acquire")
		return
	}
	cancel()
	r.admitted = time.Now()
	m.mu.Lock()
	m.business.add(time.Since(entry).Milliseconds())
	m.mu.Unlock()
	c.Next()
}

func (r *request) accountError(c *gin.Context, err error) bool {
	code := "account_concurrency_exceeded"
	name := "concurrency_limited"
	if errors.Is(err, risklimit.ErrRate) {
		code = "account_rate_limited"
		name = "rate_limited"
	} else if !errors.Is(err, risklimit.ErrConcurrency) {
		return false
	}
	metrics(r.site).inc(name)
	r.limited(c, code)
	c.Header("Retry-After", strconv.Itoa(risklimit.RetryAfter(err)))
	r.reject(c, riskcfg.Template{Status: 429, Code: code, Type: "rate_limit_error", Message: "Account limit reached. Please retry later."})
	return true
}

func (r *request) businessError(c *gin.Context, stage string) {
	// Fixed internal stages only. Never expose SQL, Redis errors or credentials.
	m := metrics(r.site)
	m.inc("business_error")
	m.inc("business_error_" + stage)
	r.reject(c, riskcfg.Template{Status: 503, Code: "account_admission_unavailable", Type: "server_error", Message: "Account admission unavailable"})
}

func (r *request) authorize(c *gin.Context, stage string) bool {
	if r.rejected || c.Request.Context().Err() != nil {
		r.rejected = true
		return false
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), businessTimeout)
	defer cancel()
	if r.business == nil || !r.business.Valid(ctx) {
		r.businessError(c, stage+"_lease")
		return false
	}
	var ok bool
	var err error
	version := c.GetInt64("auth_version")
	if token := c.GetInt("token_id"); token == 0 {
		ok, err = model.RelaySessionAuthorized(ctx, r.site, r.user, version, c.GetString("session_id"), c.GetInt64("session_version"))
	} else {
		ok, err = model.RelayAuthorized(ctx, r.site, r.user, token, version, c.GetString("token_key"))
	}
	if err != nil || ctx.Err() != nil {
		r.businessError(c, stage+"_auth")
		return false
	}
	if !ok {
		r.reject(c, riskcfg.Template{Status: 403, Code: "access_denied", Type: "permission_error", Message: "Access denied"})
		return false
	}
	// A concurrent heartbeat may have failed while authorization waited
	// for the database. Do not dispatch on a known-lost lease.
	select {
	case <-r.business.Lost():
		r.businessError(c, stage+"_lease")
		return false
	default:
		return true
	}
}
func (r *request) reject(c *gin.Context, t riskcfg.Template) {
	r.rejected = true
	common.SetContextKey(c, constant.ContextKeyResponseFailed, true)
	if c.Writer.Written() || c.Request.Context().Err() != nil {
		c.Abort()
		return
	}
	for _, name := range []string{"Content-Type", "Transfer-Encoding", "Connection", "X-Accel-Buffering"} {
		c.Writer.Header().Del(name)
	}
	err := gin.H{"type": t.Type, "code": t.Code, "message": t.Message}
	body := gin.H{"error": err}
	path := c.Request.URL.Path
	if strings.HasSuffix(path, "/messages") {
		body["type"] = "error"
	}
	if strings.Contains(path, "/models/") {
		status := "PERMISSION_DENIED"
		if t.Status == 429 {
			status = "RESOURCE_EXHAUSTED"
		} else if t.Status >= 500 {
			status = "UNAVAILABLE"
		}
		body["error"] = gin.H{"code": t.Status, "status": status, "message": t.Message, "details": []gin.H{{"reason": t.Code, "type": t.Type}}}
	}
	c.AbortWithStatusJSON(t.Status, body)
}
func blockTemplate(e riskcfg.Event, cfg riskcfg.Config) riskcfg.Template {
	t := cfg.Error
	if e.Rules.Error.Status != 0 {
		t = e.Rules.Error
	}
	category := e.Direction
	for _, d := range e.Rules.Directions {
		if d.ID == e.Direction {
			category = d.Name
			if d.Error.Status != 0 {
				t = d.Error
			}
			break
		}
	}
	if channel := cfg.ChannelErrors[strconv.Itoa(e.ChannelID)]; channel.Status != 0 {
		t = channel
	}
	t.Message = strings.NewReplacer("{request_id}", e.RequestID, "{category}", category, "{appeal_url}", cfg.AppealURL).Replace(t.Message)
	return t
}

func Rejected(c *gin.Context) bool { r := current(c); return r != nil && r.rejected }

func BeforeBilling(c *gin.Context, modelName string) bool {
	r := current(c)
	if r == nil {
		return true
	}
	if r.rejected || c.Request.Context().Err() != nil {
		r.rejected = true
		return false
	}
	path := c.Request.URL.Path
	if c.Request.Method != http.MethodPost || !(strings.HasSuffix(path, "/messages") || strings.HasSuffix(path, "/completions") || strings.HasSuffix(path, "/responses") || strings.HasSuffix(path, "/responses/compact") || strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")) {
		metrics(r.site).inc("uncovered")
		return r.authorize(c, "billing")
	}
	r.active = true
	r.model = modelName
	// Always recheck at dispatch, even if the site was off at admission.
	// The operator may enable review during a long upload or a retry.
	if !r.reviewDisabled {
		r.evaluate(c, nil)
	}
	return r.authorize(c, "billing")
}
func Retry(c *gin.Context) {
	if r := current(c); r != nil {
		r.retry = true
	}
}

// BeforeSend runs immediately before the transport. Returning false is a
// terminal local decision, never a channel error, fee, or reason to retry.
func BeforeSend(c *gin.Context, req *http.Request) bool {
	r := current(c)
	if r == nil {
		return true
	}
	if r.rejected || c.Request.Context().Err() != nil {
		r.rejected = true
		return false
	}
	if r.active {
		r.evaluate(c, req)
	}
	if !r.authorize(c, "send") {
		return false
	}
	if c.Request.Context().Err() != nil {
		r.rejected = true
		return false
	}
	metrics(r.site).inc("sent")
	if d := r.last; d != nil {
		d.event.SentAt = time.Now().UnixMilli()
		if d.delivery != nil && d.delivery.sent.CompareAndSwap(0, d.event.SentAt) && d.delivery.saved.Load() {
			markSent(d.event)
		}
		if !d.persisted && d.event.Result != "" && d.event.Result != "off" && d.event.Result != "exempt" && d.event.Result != "observe" {
			d.persisted = true
			saveMetadata(d.event, d.cfg)
		}
	}
	return true
}

func BeforeSDKSend(c *gin.Context, body []byte) bool {
	return BeforeSend(c, &http.Request{ContentLength: int64(len(body)), GetBody: func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}})
}

// FirstToken measures the original client-visible request clock, after
// business admission, including any applicable review. Provider and local review costs are reported separately.
func FirstToken(c *gin.Context, at time.Time) {
	r := current(c)
	if r == nil || r.admitted.IsZero() || at.Before(r.admitted) {
		return
	}
	m := metrics(r.site)
	m.mu.Lock()
	m.firstToken.add(at.Sub(r.admitted).Milliseconds())
	m.mu.Unlock()
}
