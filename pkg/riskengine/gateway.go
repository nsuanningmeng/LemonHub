package riskengine

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/service"
)

func protectedClient() *http.Client {
	client := service.NewStrictSSRFProtectedHTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.Timeout = 30 * time.Second
	return client
}

var gateway = newEngine(protectedClient())

func Stats(config ...riskcfg.Config) any {
	pools := gateway.scheduler.stats()
	if len(config) > 0 && config[0].Workers > 0 {
		pools.WorkerCapacity, pools.QueueCapacity, pools.QueueByteCapacity = config[0].Workers, config[0].Queue, config[0].QueueBytes
	}
	return struct {
		queueStats
		Nodes []nodeStats `json:"nodes"`
	}{pools, gateway.stats()}
}

// Available only consults local health before account review admission.
func Available(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config) bool {
	if !cfg.Enabled {
		return false
	}
	status := gateway.scheduler.stats()
	if status.Queued >= cfg.Queue && status.Workers >= cfg.Workers || status.ActiveBytes+status.QueueBytes >= cfg.QueueBytes {
		return false
	}
	plans, _ := gateway.routes(ctx, p, cfg, true)
	return len(plans) > 0
}

// StopAndWait is used only after HTTP admission and observations have
// stopped. Timed-out sends and late callbacks can outlive the relay decision.
func StopAndWait(ctx context.Context) error {
	return gateway.stopAndWait(ctx)
}

func (e *engine) stopAndWait(ctx context.Context) error {
	e.mu.Lock()
	e.stopping = true
	e.mu.Unlock()
	for {
		e.mu.Lock()
		probes := e.probes
		e.mu.Unlock()
		queue := e.scheduler.stats()
		if probes == 0 && queue.Workers == 0 && queue.Queued == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// A probe has no customer input and no eligibility to change a relay decision.
func Probe(ctx context.Context, n riskcfg.Node) error { return gateway.probe(ctx, n, "") }

// Review accepts an immutable, structured text snapshot. Callers supply the
// original audit deadline (including extraction) and an authorization recheck
// safe for concurrent use by independent providers.
func Review(ctx context.Context, p riskcfg.Policy, cfg riskcfg.Config, input string, recheck func(context.Context) bool) riskcfg.Result {
	return gateway.review(ctx, p, cfg, input, recheck)
}
