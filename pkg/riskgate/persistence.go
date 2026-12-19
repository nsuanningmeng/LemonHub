package riskgate

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/pkg/riskengine"
)

// A saturated telemetry pool cannot consume all evidence slots. Background
// jobs retain immutable snapshots, with an independent cap on in-flight bytes.
var telemetry = make(chan struct{}, 32)
var evidence = make(chan struct{}, 32)
var diagnostics = make(chan struct{}, 4)
var observations = make(chan struct{}, 4)
var observing sync.WaitGroup
var pendingBytes atomic.Int64
var tasks sync.WaitGroup

func background(cfg riskcfg.Config) time.Duration {
	if cfg.BackgroundMS > 0 {
		return time.Duration(cfg.BackgroundMS) * time.Millisecond
	}
	return 10 * time.Second
}

// Delivery and detached evidence persistence may finish in either order.
// Both paths use the same immutable request ID, without retaining Gin.
type delivery struct {
	sent  atomic.Int64
	saved atomic.Bool
}

func saveHit(e riskcfg.Event, raw []byte, cfg riskcfg.Config, receipt *delivery) <-chan struct{} {
	return persist(e, raw, cfg, receipt)
}

func saveMetadata(e riskcfg.Event, cfg riskcfg.Config) {
	persist(e, nil, cfg, nil)
}

func persist(e riskcfg.Event, raw []byte, cfg riskcfg.Config, receipt *delivery) <-chan struct{} {
	hit := receipt != nil
	done := make(chan struct{})
	pool := telemetry
	if hit {
		pool = evidence
	}
	select {
	case pool <- struct{}{}:
	default:
		metrics(e.SiteID).inc("storage_errors")
		if !hit {
			close(done)
			return done
		}
		// Even when the evidence queue is full, reserve a small, separate
		// budget to record a missing snapshot without retaining any body.
		raw = nil
		pool = diagnostics
		select {
		case pool <- struct{}{}:
		default:
			close(done)
			return done
		}
	}
	if !hit {
		raw = nil
		e.Rules = riskcfg.Policy{}
		e.Details.Scores = nil
	}
	n := int64(len(raw))
	if pendingBytes.Add(n) > 128<<20 {
		pendingBytes.Add(-n)
		n = 0
		raw = nil
		metrics(e.SiteID).inc("storage_errors")
	}
	tasks.Go(func() {
		defer func() {
			if recover() != nil {
				metrics(e.SiteID).inc("storage_errors")
			}
			pendingBytes.Add(-n)
			<-pool
			close(done)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), background(cfg))
		defer cancel()
		if receipt != nil && e.SentAt == 0 {
			e.SentAt = receipt.sent.Load()
		}
		if err := model.RecordRiskEvent(ctx, &e, raw, cfg); err != nil {
			metrics(e.SiteID).inc("storage_errors")
			return
		}
		if receipt != nil {
			receipt.saved.Store(true)
			if sent := receipt.sent.Load(); sent != 0 && e.SentAt == 0 {
				e.SentAt = sent
				markSent(e)
			}
		}
	})
	return done
}
func markSent(e riskcfg.Event) {
	select {
	case telemetry <- struct{}{}:
		tasks.Go(func() {
			defer func() { <-telemetry }()
			if err := model.MarkRiskSent(e.RequestID, e.SentAt); err != nil {
				metrics(e.SiteID).inc("storage_errors")
			}
		})
	default:
		metrics(e.SiteID).inc("storage_errors")
	}
}

// Job ownership and idempotency live in the main DB, separate from LOG_DB.
func RunJobs(ctx context.Context) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			scan, cancel := context.WithTimeout(ctx, 10*time.Second)
			sites, err := model.RiskSiteIDs(scan)
			cancel()
			if err != nil {
				continue
			}
			for _, site := range sites {
				load, stop := context.WithTimeout(ctx, time.Second)
				cfg, err := model.GetRiskConfig(load, site)
				stop()
				if err != nil {
					continue
				}
				job, finish := context.WithTimeout(ctx, background(cfg))
				if model.RunRiskJobs(job, site, cfg) != nil {
					common.SysError("content risk background job incomplete")
				}
				finish()
			}
		}
	}
}

func waitRiskTasks(ctx context.Context, group *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() { group.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Drain waits for observations, detached writes and local usage counters.
func Drain(ctx context.Context) error {
	if err := waitRiskTasks(ctx, &observing); err != nil {
		return err
	}
	return drainWrites(ctx)
}

func drainWrites(ctx context.Context) error {
	if err := waitRiskTasks(ctx, &tasks); err != nil {
		return err
	}
	return drainOmni(ctx)
}

// HTTP admission has stopped. Observations can start reviews, and late
// review callbacks can enqueue writes. Wait for each producer before waiting
// on its consumers so an empty write group cannot race a later Add.
func Shutdown(ctx context.Context) error {
	if err := waitRiskTasks(ctx, &observing); err != nil {
		return err
	}
	if err := riskengine.StopAndWait(ctx); err != nil {
		return err
	}
	return drainWrites(ctx)
}
