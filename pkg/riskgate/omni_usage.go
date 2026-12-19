package riskgate

import (
	"context"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/tiktoken-go/tokenizer"
)

// Tokenization and SQL must not occupy a review lane or change its decision.
// A single short-lived worker drains concurrent shards in batches. The
// gateway's normal shutdown barrier also waits for this worker.
var omniQueue struct {
	sync.Mutex
	done    chan struct{}
	pending []riskengine.OmniSubmission
	bytes   int
}

func WithOmniUsage(ctx context.Context, site int) context.Context {
	return riskengine.WithOmniMeter(ctx, site, enqueueOmni)
}

func enqueueOmni(item riskengine.OmniSubmission) {
	omniQueue.Lock()
	defer omniQueue.Unlock()
	if len(omniQueue.pending) >= 4096 {
		metrics(item.SiteID).inc("omni_meter_errors")
		return
	}
	if omniQueue.bytes+len(item.Input) > 16<<20 {
		// Still count the call, visibly marked as unmeasured.
		item.Input = ""
	} else {
		// A substring may otherwise pin the entire conversation.
		item.Input = strings.Clone(item.Input)
		omniQueue.bytes += len(item.Input)
	}
	omniQueue.pending = append(omniQueue.pending, item)
	if omniQueue.done == nil {
		omniQueue.done = make(chan struct{})
		go writeOmniUsage()
	}
}

func drainOmni(ctx context.Context) error {
	omniQueue.Lock()
	done := omniQueue.done
	omniQueue.Unlock()
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

var omniCodec = sync.OnceValues(func() (tokenizer.Codec, error) {
	return tokenizer.Get(tokenizer.Cl100kBase)
})

func estimateOmni(text string) (tokens int64) {
	defer func() {
		if recover() != nil {
			tokens = 0
		}
	}()
	codec, err := omniCodec()
	if err != nil {
		return 0
	}
	// The codec's byte-pair merge is quadratic on long uninterrupted runs.
	// Bound the work for custom nodes accepting unusually large requests.
	for len(text) > 0 {
		end := min(len(text), 8192)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		count, err := codec.Count(text[:end])
		if err != nil || count <= 0 {
			return 0
		}
		tokens += int64(count)
		text = text[end:]
	}
	return tokens
}

func writeOmniUsage() {
	for {
		omniQueue.Lock()
		items := omniQueue.pending
		omniQueue.pending, omniQueue.bytes = nil, 0
		if len(items) == 0 {
			close(omniQueue.done)
			omniQueue.done = nil
			omniQueue.Unlock()
			return
		}
		omniQueue.Unlock()
		flushOmniUsage(items)
	}
}

func flushOmniUsage(items []riskengine.OmniSubmission) {
	defer func() {
		if recover() != nil {
			for _, item := range items {
				metrics(item.SiteID).inc("omni_meter_errors")
			}
		}
	}()
	type bucket struct {
		site int
		day  int64
		hash string
	}
	rows := make(map[bucket]*model.RiskOmniDaily)
	for i, item := range items {
		k := bucket{item.SiteID, item.Day, item.KeyHash}
		row := rows[k]
		if row == nil {
			row = &model.RiskOmniDaily{SiteID: k.site, Day: k.day, KeyHash: k.hash}
			rows[k] = row
		}
		row.Calls++
		switch {
		case item.Failed:
			row.FailedCalls++
			row.FailedTokens += estimateOmni(item.Input)
		case item.ReportedTokens > 0:
			row.ReportedCalls++
			row.ReportedTokens += item.ReportedTokens
		default:
			if n := estimateOmni(item.Input); n > 0 {
				row.EstimatedTokens += n
			} else {
				row.UncountedCalls++
			}
		}
		items[i].Input = ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, row := range rows {
		if err := model.AddRiskOmniDaily(ctx, *row); err != nil {
			metrics(row.SiteID).inc("omni_meter_errors")
		}
	}
}
