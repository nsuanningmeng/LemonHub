package riskgate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/QuantumNous/new-api/pkg/risklimit"
	"github.com/gin-gonic/gin"
)

// Reserve before materializing a disk-backed body. The gateway storage itself
// is immutable for the life of this request and has its own independent cap.
var extracting atomic.Int64

// ExcludeToolProbeWait preserves the remainder of the shared review budget
// while the relay waits for synthetic tool detection. That wait can outlast
// the entire review timeout before the rewritten body reaches BeforeSend.
// Neither a spent review budget nor the client deadline can be renewed.
func ExcludeToolProbeWait(c *gin.Context, started time.Time) {
	r := current(c)
	if r == nil || !r.active || r.rejected || !started.Before(r.deadline) {
		return
	}
	r.deadline = r.deadline.Add(time.Since(started))
}

func (r *request) evaluate(c *gin.Context, outbound *http.Request) {
	start := time.Now()
	// A disabled site has no running review clock, including when a
	// lookup failed during the previous attempt. Never renew a budget
	// that was already started while review was enabled.
	if r.reviewStarted.IsZero() || (r.reviewDisabled && r.deadline.IsZero()) {
		r.reviewStarted = start
	}
	channel := c.GetInt("channel_id")
	parent := c.Request.Context()
	prior := r.last
	// Once a review has failed, do not retry that outage on the same attempt.
	// A newly selected channel still needs its own policy check.
	if outbound != nil && !r.retry && prior != nil && prior.event.ChannelID == channel && (prior.event.Result == "fault" || prior.event.Result == "timeout") {
		return
	}
	retry := r.retry
	r.retry = false
	e := riskcfg.Event{SiteID: r.site, UserID: r.user, Username: common.GetContextKeyString(c, constant.ContextKeyUserName),
		RequestID: r.id, ChannelID: channel, Model: r.model, Path: c.Request.URL.Path,
		StartedAt: start.UnixMilli(), AdmittedAt: r.admitted.UnixMilli()}
	// Each attempt tracks its own dispatch for upstream signals. Evidence
	// shares the first dispatch across retries, even if that attempt was
	// exempt from recording. A sent request is never auto-confirmed.
	if r.delivery == nil {
		r.delivery = &delivery{}
	}
	d := &decision{event: e, delivery: r.delivery}
	r.last = d
	defer func() {
		if recover() != nil && !r.rejected && d.event.Result != "block" {
			d.finish(riskcfg.Result{Result: "fault", Reason: "review_panic"})
		}
	}()
	lookupDeadline := start.Add(150 * time.Millisecond)
	if !r.deadline.IsZero() && r.deadline.Before(lookupDeadline) {
		lookupDeadline = r.deadline
	}
	lookup, stop := context.WithDeadline(parent, lookupDeadline)
	defer stop()
	route, err := model.ReadRiskRoute(lookup, e)
	if err != nil {
		if r.reviewDisabled {
			d.skip(prior, "off")
			return
		}
		d.fault("channel_or_whitelist_unavailable")
		return
	}
	cfg, err := route.Config(lookup)
	if err != nil {
		if r.reviewDisabled {
			d.skip(prior, "off")
			return
		}
		d.fault("configuration_unavailable")
		return
	}
	d.cfg = cfg
	d.event.Mode = cfg.Mode
	d.event.Version = cfg.Version
	r.reviewDisabled = !cfg.Enabled
	if r.reviewDisabled {
		d.skip(prior, "off")
		return
	}
	if r.deadline.IsZero() {
		r.deadline = r.reviewStarted.Add(time.Duration(cfg.WaitMS) * time.Millisecond)
	}
	d.event.Deadline = r.deadline.UnixMilli()
	if !route.ContentRiskEnabled {
		d.skip(prior, "off")
		return
	}
	version := route.GrantVersion
	d.event.ExemptionVersion = version
	if route.Exempt() {
		d.skip(prior, "exempt")
		return
	}
	policy, ok := cfg.Policy(route.ContentRiskPolicy)
	if !ok {
		d.fault("missing_policy")
		return
	}
	d.event.Policy = policy.ID
	d.event.Rules = policy
	same := prior != nil && prior.event.Version == cfg.Version && prior.event.Policy == policy.ID && prior.event.ExemptionVersion == version
	if same && !retry && prior.event.ChannelID == channel && prior.event.Result == "observe" {
		r.last = prior
		return
	}
	if !riskengine.Available(WithOmniUsage(parent, r.site), policy, cfg) {
		d.fault("no_available_node")
		return
	}
	if !time.Now().Before(r.deadline) {
		d.fault("budget_exhausted")
		return
	}
	ctx, cancel := context.WithDeadline(parent, r.deadline)
	defer cancel()

	// The pre-billing pass already held an audit slot. Only reacquire for
	// another submission if the adapter actually changed the effective input.
	var lease *risklimit.Lease
	if cfg.Mode == "block" && (!same || outbound == nil) {
		lease = r.reviewSlot(ctx, c, d)
		if lease == nil {
			return
		}
		defer lease.Release()
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > cfg.MaxBytes {
		d.fault("snapshot_limit")
		return
	}
	size := storage.Size()
	if outbound != nil {
		if outbound.GetBody == nil {
			d.fault("adapter_input_unavailable")
			return
		}
		if outbound.ContentLength < 0 || outbound.ContentLength > cfg.MaxBytes {
			d.fault("adapter_input_limit")
			return
		}
		// A non-nil body with length zero can be chunked. Reserve the
		// full bound in that case, before reading any bytes.
		if outbound.ContentLength == 0 {
			size += cfg.MaxBytes
		} else {
			size += outbound.ContentLength
		}
	}
	reserved := max(4096, size)
	if extracting.Add(reserved) > min(cfg.QueueBytes, int64(128<<20)) {
		extracting.Add(-reserved)
		d.fault("snapshot_capacity")
		return
	}
	defer extracting.Add(-reserved)
	var raw, body []byte
	if outbound == nil {
		raw, err = storage.Bytes()
		if err != nil {
			d.fault("snapshot_failed")
			return
		}
		body = raw
	} else {
		reader, err := outbound.GetBody()
		if err != nil {
			d.fault("adapter_input_unavailable")
			return
		}
		defer reader.Close()
		body, err = readReplay(reader, outbound.ContentLength, cfg.MaxBytes)
		if err != nil {
			d.fault("adapter_input_limit")
			return
		}
	}
	input, gap, err := extract(ctx, body)
	if err != nil {
		if gap == "" {
			gap = "unsupported_input"
		}
		d.fault(gap)
		return
	}
	if ctx.Err() != nil || !time.Now().Before(r.deadline) {
		d.fault("budget_exhausted")
		return
	}
	d.digest = sha256.Sum256([]byte(input))
	if same && prior.covers(d.digest, gap) {
		r.last = prior
		prior.event.ChannelID = channel
		if retry {
			prior.event.SentAt = 0
		}
		return
	}
	// Identical effective input needs no second materialization of the
	// original disk snapshot. Changed input still needs it for evidence.
	if outbound != nil {
		raw, err = storage.Bytes()
		if err != nil {
			d.fault("snapshot_failed")
			return
		}
	}
	if cfg.Mode == "observe" {
		d.finish(riskcfg.Result{Result: "observe"})
		observe(*d, input, raw, gap)
		return
	}
	if lease == nil {
		lease = r.reviewSlot(ctx, c, d)
		if lease == nil {
			return
		}
		defer lease.Release()
	}
	cacheCtx, stopCache := context.WithTimeout(ctx, 25*time.Millisecond)
	epoch, cacheErr := model.RiskCacheEpoch(cacheCtx, r.site, policy.ID)
	stopCache()
	key := cacheKey{r.site, r.user, policy.ID, cfg.Version, version, epoch, d.digest}
	cached := cacheErr == nil && gap == "" && decisions.hit(key)
	child, stopReview := context.WithCancel(ctx)
	defer stopReview()
	if lost := lease.Lost(); lost != nil {
		go func() {
			select {
			case <-lost:
				stopReview()
			case <-ctx.Done():
			}
		}()
	}
	if !cached && gap == "" && cacheErr == nil {
		child = riskengine.WithReuse(child, r.site, r.user, cfg.Version, version, policy.ID, key.epoch)
	}
	var elapsed atomic.Int64
	child = riskengine.WithTiming(child, &elapsed)
	// Reused decisions still require the same final grant and lease checks.
	result := riskcfg.Result{Result: "pass", Reason: "complete_cache"}
	if !cached {
		result = run(child, *d, input, raw)
	}
	defer func() {
		m := metrics(r.site)
		m.mu.Lock()
		m.provider.add(elapsed.Load())
		m.gateway.add(max(0, d.event.DurationMS-elapsed.Load()))
		m.mu.Unlock()
	}()
	if parent.Err() != nil {
		r.rejected = true
		metrics(r.site).inc("cancelled")
		return
	}
	if result.Result == "cancelled" {
		d.fault("review_lease_lost")
		return
	}
	if result.Result != "timeout" && result.Result != "fault" {
		// An exemption published while the provider was working fences the
		// result, even if the exemption has already been revoked again.
		current, err := model.ReadRiskRoute(ctx, d.event)
		switch {
		case err != nil && result.Result == "block":
			// A confirmed rejection survives a failed final read, but that
			// uncertainty must suppress automatic enforcement.
			result.Penalties = nil
		case err != nil:
			d.fault("channel_or_whitelist_unavailable")
			return
		case current.Exempt():
			d.skip(nil, "exempt")
			return
		case current.GrantVersion != version:
			d.fault("whitelist_changed")
			return
		case !current.Applies(d.event, cfg.DefaultPolicy):
			d.fault("policy_changed")
			return
		}
		if !lease.Valid(ctx) {
			if result.Result != "block" {
				d.fault("review_lease_lost")
				return
			}
			result.Penalties = nil
		}
	}
	if ctx.Err() != nil || !time.Now().Before(r.deadline) {
		result.Penalties = nil
		if result.Result == "pass" || result.Result == "review" {
			d.fault("budget_exhausted")
			return
		}
	}
	if outbound != nil && result.Result == "block" {
		// A channel can inject or rewrite instructions. The original body
		// alone cannot prove that a newly blocked instruction came from the user.
		if original, _, err := extract(ctx, raw); err != nil || original != input {
			result.Penalties = nil
			result.Reason = "adapter_input_changed"
		}
	}
	if gap != "" {
		result.Missing = append(result.Missing, gap)
		if result.Result != "block" {
			result.Result = "fault"
			result.Reason = gap
		}
		result.Penalties = nil
	}
	if result.Result == "block" {
		// A confirmed rejection is terminal even if metrics, release or
		// evidence storage subsequently fail.
		r.rejected = true
		defer r.reject(c, blockTemplate(d.event, cfg))
	}
	d.finish(result)
	lease.Release()
	if cached {
		metrics(r.site).inc("cache_hits")
	} else if cacheErr == nil && result.Result == "pass" && len(result.Missing) == 0 &&
		child.Err() == nil && time.Now().Before(r.deadline) {
		// Keep clipped decisions scoped to actual reviewed fragments. An
		// exact gateway-cache hit would discard the omission marker.
		if result.Reason == "complete" {
			decisions.save(key)
		}
		if hits := riskengine.Commit(child); hits > 0 {
			m := metrics(r.site)
			m.mu.Lock()
			m.counts["shard_cache_hits"]++
			m.counts["shards_reused"] += int64(hits)
			m.mu.Unlock()
		}
	}
	if result.Result == "block" || result.Result == "review" || len(result.Hits) > 0 {
		d.persisted = true
		done := saveHit(d.event, raw, cfg, d.delivery)
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
}

// A newly introduced external history reference or media item can leave the
// selected text unchanged. Even identical text cannot cover that gap.
func (d *decision) covers(digest [sha256.Size]byte, gap string) bool {
	return gap == "" && d.digest == digest && (d.event.Result == "pass" || d.event.Result == "review")
}

// Read a replay in one allocation when the transport knows its length.
// Check both ends: a partial or oversized replay must never match a prior pass.
func readReplay(r io.Reader, length, limit int64) ([]byte, error) {
	if length < 0 || length > limit {
		return nil, http.ErrContentLength
	}
	if length == 0 {
		body, err := io.ReadAll(io.LimitReader(r, limit+1))
		if int64(len(body)) > limit {
			return nil, http.ErrContentLength
		}
		return body, err
	}
	// Require a clean EOF. ReadFull(length+1) cannot distinguish one
	// from a reader returning an explicit ErrUnexpectedEOF on its last byte.
	buf := bytes.NewBuffer(make([]byte, 0, length+bytes.MinRead+1))
	n, err := io.CopyN(buf, r, length+1)
	switch {
	case err == io.EOF && n == length:
		return buf.Bytes(), nil
	case err == io.EOF:
		return nil, io.ErrUnexpectedEOF
	case err == nil:
		return nil, http.ErrContentLength
	default:
		return nil, err
	}
}

func (r *request) reviewSlot(ctx context.Context, c *gin.Context, d *decision) *risklimit.Lease {
	acquire, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	lease, err := risklimit.Acquire(acquire, r.site, r.user, r.id, r.limits, true)
	if err != nil {
		if !riskengine.Available(WithOmniUsage(ctx, r.site), d.event.Rules, d.cfg) || !r.accountError(c, err) {
			d.fault("review_coordination")
		}
	}
	return lease
}

func run(ctx context.Context, d decision, input string, raw []byte) riskcfg.Result {
	e := d.event
	ctx = riskengine.WithAccount(ctx, e.SiteID, e.UserID)
	ctx = WithOmniUsage(ctx, e.SiteID)
	ctx = riskengine.WithLateHit(ctx, func(result riskcfg.Result) {
		result.Result = "late_hit"
		late := d
		late.finish(result)
		saveHit(late.event, raw, d.cfg, d.delivery)
	})
	result := riskengine.Review(ctx, e.Rules, d.cfg, input, func(ctx context.Context) bool {
		return model.RiskDispatchAllowed(ctx, e, d.cfg.DefaultPolicy)
	})
	if e.Rules.UsesOmniCurrentTurn() {
		metrics(e.SiteID).omniSelection(len(input), result)
	}
	return result
}
func (d *decision) skip(prior *decision, result string) {
	d.event.Result = result
	if prior == nil || prior.event.Result != result {
		metrics(d.event.SiteID).inc(result)
	}
}
func (d *decision) fault(reason string) {
	d.finish(riskcfg.Result{Result: "fault", Reason: reason})
}
func (d *decision) finish(result riskcfg.Result) {
	e := &d.event
	e.Result, e.Reason, e.Direction = result.Result, result.Reason, result.Direction
	e.Details = result
	e.DecidedAt = time.Now().UnixMilli()
	e.DurationMS = max(0, e.DecidedAt-e.StartedAt)
	nodes := []string{}
	for _, s := range result.Scores {
		if !slices.Contains(nodes, s.Node) {
			nodes = append(nodes, s.Node)
		}
	}
	e.Node = strings.Join(nodes, ",")
	m := metrics(e.SiteID)
	m.inc(e.Result)
	if len(result.Missing) > 0 || result.Result == "fault" || result.Result == "timeout" {
		m.inc("uncovered")
	}
	if e.Result != "observe" {
		m.timing(e.DurationMS, e.Mode == "observe")
	}
}
func observe(d decision, input string, raw []byte, gap string) {
	select {
	case observations <- struct{}{}:
	default:
		metrics(d.event.SiteID).inc("observe_rejected")
		return
	}
	observing.Go(func() {
		defer func() {
			<-observations
			if recover() != nil {
				metrics(d.event.SiteID).inc("observe_errors")
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), background(d.cfg))
		defer cancel()
		result := run(ctx, d, input, raw)
		if gap != "" {
			result.Missing = append(result.Missing, gap)
		}
		if len(result.Hits) == 0 {
			metrics(d.event.SiteID).inc("observe_" + result.Result)
			metrics(d.event.SiteID).timing(result.DurationMS, true)
			return
		}
		result.Result = "observe_hit"
		result.Penalties = nil
		d.finish(result)
		saveHit(d.event, raw, d.cfg, d.delivery)
	})
}
