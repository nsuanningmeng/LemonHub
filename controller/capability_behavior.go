package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Admission is shared by successive workers. A slow stream from an earlier
// generation must not take a slot from the new worker when it finishes.
type behaviorBudget struct {
	maxBytes   int64
	maxStreams int32
	used       atomic.Int64
	active     atomic.Int32
}

var behaviorBuffers = behaviorBudget{maxBytes: 16 << 20, maxStreams: 64}

const maxBehaviorResponse = 128 << 10

func (b *behaviorBudget) reserve(n int) bool {
	if b.used.Add(int64(n)) > b.maxBytes {
		b.used.Add(-int64(n))
		return false
	}
	return true
}

type behaviorQueue struct {
	analysis chan behaviorWork
	events   chan service.CapabilityObservation
	gemini   chan geminiChannelEvent
	budget   *behaviorBudget
	send     sync.RWMutex
	stopped  atomic.Bool
}

func newBehaviorQueue() *behaviorQueue {
	return &behaviorQueue{
		analysis: make(chan behaviorWork, 8),
		events:   make(chan service.CapabilityObservation, 1024),
		gemini:   make(chan geminiChannelEvent, geminiDiscoveryBatch),
		budget:   &behaviorBuffers,
	}
}

// Fence submissions before the worker drains. Never hold the lock while
// allocating buffers, parsing requests, writing to clients or draining jobs.
func (q *behaviorQueue) stop() {
	q.send.Lock()
	q.stopped.Store(true)
	q.send.Unlock()
}

func (q *behaviorQueue) available() bool {
	return !q.stopped.Load() && len(q.analysis) < cap(q.analysis) &&
		len(q.events) < cap(q.events) && q.budget.used.Load() < q.budget.maxBytes
}

func (q *behaviorQueue) offer(job behaviorWork) bool {
	if !q.send.TryRLock() {
		return false
	}
	defer q.send.RUnlock()
	if q.stopped.Load() {
		return false
	}
	job.budget = q.budget
	select {
	case q.analysis <- job:
		return true
	default:
		return false
	}
}

type capabilityResponse struct {
	gin.ResponseWriter
	profile        *model.ChannelCapability
	queue          *behaviorQueue
	check          *behaviorCheck
	body           []byte
	invalid        bool
	deliveryFailed bool
}

func startCapabilityCapture(c *gin.Context, info *relaycommon.RelayInfo, p *model.ChannelCapability) *capabilityResponse {
	q := capabilityRuntime.observer.Load()
	if q == nil || !q.available() || capabilityOverloaded() || service.CapabilityHasExternalContext(info.Request) {
		return nil
	}
	if q.budget.active.Add(1) > q.budget.maxStreams {
		q.budget.active.Add(-1)
		return nil
	}
	w := &capabilityResponse{ResponseWriter: c.Writer, profile: p, queue: q}
	c.Writer, info.CapabilityWire = w, w.observeRequest
	return w
}

func (w *capabilityResponse) release(c *gin.Context, info *relaycommon.RelayInfo) {
	c.Writer, info.CapabilityWire = w.ResponseWriter, nil
	w.discard()
	w.queue.budget.active.Add(-1)
}

func (w *capabilityResponse) discard() {
	w.invalid = true
	if w.body != nil {
		w.queue.budget.used.Add(-int64(cap(w.body)))
		w.body = nil
	}
}

func (w *capabilityResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Preserve a writer's optional error-aware flush and write deadlines.
func (w *capabilityResponse) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err != nil {
		w.deliveryFailed = true
		w.discard()
	}
	return err
}

// Always write to the client first. Only grow the observation buffer after
// reserving the full new capacity, including the transient copy during growth.
func (w *capabilityResponse) capture(n, want int, err error) []byte {
	if err != nil || n != want {
		w.deliveryFailed = true
		w.discard()
		return nil
	}
	if w.invalid || w.check == nil {
		return nil
	}
	if n > maxBehaviorResponse-len(w.body) ||
		w.check.skip.Load() || w.queue.stopped.Load() {
		w.discard()
		return nil
	}
	start := len(w.body)
	end := start + n
	if end > cap(w.body) {
		size := min(maxBehaviorResponse, max(512, end, cap(w.body)*2))
		if !w.queue.budget.reserve(size) {
			w.discard()
			return nil
		}
		next := make([]byte, end, size)
		copy(next, w.body)
		if w.body != nil {
			w.queue.budget.used.Add(-int64(cap(w.body)))
		}
		w.body = next
	} else {
		w.body = w.body[:end]
	}
	return w.body[start:]
}

func (w *capabilityResponse) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	copy(w.capture(n, len(b), err), b)
	return n, err
}

func (w *capabilityResponse) WriteString(s string) (int, error) {
	n, err := w.ResponseWriter.WriteString(s)
	copy(w.capture(n, len(s), err), s)
	return n, err
}

// Only the single FIFO consumer touches rules and duplicate. The skip flag
// lets a live stream stop retaining data as soon as no rule applies.
type behaviorCheck struct {
	rules     *service.CapabilityRules
	duplicate string
	skip      atomic.Bool
}

type behaviorWork struct {
	check             *behaviorCheck
	profile           *model.ChannelCapability
	budget            *behaviorBudget
	request, response []byte
	stream            bool
	key, upstream     string
	observation       service.CapabilityObservation
}

// The final request bytes are immutable, including after replay storage
// closes. Charge the whole backing buffer while the worker retains it.
// Responses still need a copy because writers can immediately reuse buffers.
func (w *capabilityResponse) observeRequest(data []byte) {
	q := w.queue
	if w.invalid || w.check != nil || len(data) == 0 || cap(data) > 4<<20 ||
		!q.available() || !q.budget.reserve(cap(data)) {
		w.discard()
		return
	}
	// The worker owns the reservation only after a successful send.
	defer func() {
		if recover() != nil || w.check == nil {
			q.budget.used.Add(-int64(cap(data)))
			w.discard()
		}
	}()
	check := new(behaviorCheck)
	if q.offer(behaviorWork{check: check, profile: w.profile, request: data}) {
		w.check = check
	}
}

func (w *capabilityResponse) submit(c *gin.Context, info *relaycommon.RelayInfo, obs service.CapabilityObservation) bool {
	if w.invalid || w.check == nil || w.check.skip.Load() || len(w.body) == 0 || obs.Reported <= 0 ||
		(obs.Estimated >= 4096 && int64(obs.Reported)*10 < int64(obs.Estimated)*7) ||
		c.GetBool("relay_stream_write_failed") || common.GetContextKeyBool(c, constant.ContextKeyResponseFailed) {
		return false
	}
	// Observation errors must not alter an already delivered response.
	defer func() {
		if recover() != nil {
			w.discard()
		}
	}()
	upstream := info.GetUpstreamModelName()
	if w.Status() != http.StatusOK || len(upstream) > 255 {
		return false
	}
	job := behaviorWork{check: w.check, profile: w.profile, response: w.body, observation: obs,
		stream:   info.IsStream || strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream"),
		upstream: strings.Clone(upstream)}
	if obs.Protocol != nil {
		job.key = obs.Protocol.KeyFingerprint
	} else if common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey) {
		job.key = service.CapabilityKeyFingerprint(common.GetContextKeyString(c, constant.ContextKeyChannelKey))
	}
	if !w.queue.offer(job) {
		return false
	}
	w.body = nil // the worker now holds the buffer and its reservation
	return true
}

func (job behaviorWork) analyze() {
	// A malformed provider response or unsupported shape must not stop the
	// monitor. Do not log the fault value as it may contain user text.
	defer func() {
		if job.budget != nil {
			job.budget.used.Add(-int64(cap(job.request) + cap(job.response)))
		}
		if recover() != nil {
			if job.check != nil {
				job.check.skip.Store(true)
			}
			common.SysError("skipped an invalid channel behavior sample")
		}
	}()
	if job.request != nil {
		job.check.rules = service.DetectCapabilityRules(job.request, job.profile)
		if job.check.rules == nil {
			job.check.skip.Store(true)
			return
		}
		if challenge := job.check.rules.RecallIdentity(); challenge != "" {
			job.check.duplicate = challenge
			return
		}
		// Preserve the existing replay identifier without concatenating and
		// converting multi-megabyte bodies into another large allocation.
		mac := hmac.New(sha256.New, []byte(common.CryptoSecret))
		mac.Write([]byte("capability/replay/"))
		mac.Write(job.request)
		job.check.duplicate = hex.EncodeToString(mac.Sum(nil)[:12])
		return
	}
	obs := job.observation
	sample := &service.BehaviorSample{At: obs.At, Skipped: true}
	obs.Behavior = sample
	defer queueCapabilityObservation(obs)
	if job.check.rules == nil {
		return
	}
	answer, ok := service.DecodeCapabilityAnswer(job.profile.Protocol, job.response, job.stream)
	if !ok {
		return
	}
	pass, reason := job.check.rules.Evaluate(answer)
	if !pass && reason == "" {
		return
	}
	// The same profile can rotate credentials or be routed to a different
	// underlying model. Never compare those populations with one another.
	scope := []string{job.profile.RouteHash, job.key, job.upstream, answer.Model, job.check.rules.Fingerprint}
	if job.stream {
		scope = append(scope, "stream")
	}
	if obs.Protocol != nil && obs.Protocol.UpstreamProtocol != job.profile.Protocol {
		scope = append(scope, obs.Protocol.UpstreamProtocol)
	}
	id, err := common.Marshal(scope)
	if err != nil {
		return
	}
	sample.Fingerprint = common.GenerateHMAC("capability/group/" + string(id))[:32]
	if obs.Protocol != nil && job.upstream == job.profile.UpstreamModel && obs.UserID > 0 && obs.Protocol.Stream == job.stream {
		sample.Wire = obs.Protocol.UpstreamProtocol
	}
	sample.Actor = common.GenerateHMAC("capability/user/" + strconv.Itoa(obs.UserID))[:16]
	sample.KeyFingerprint = job.key
	sample.Duplicate = job.check.duplicate
	sample.Tokens = obs.Reported
	sample.Stream = job.stream
	sample.Failure = reason
	sample.Skipped = false
}
