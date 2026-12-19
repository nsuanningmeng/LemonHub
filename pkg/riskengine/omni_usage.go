package riskengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"time"

	"github.com/tidwall/gjson"
)

// OmniSubmission describes one HTTP attempt that reached the wire. Input is
// transient, exclusively for local counting. Never retain or log the input.
type OmniSubmission struct {
	SiteID         int
	KeyHash        string
	Day            int64
	Input          string
	ReportedTokens int64
	Failed         bool
}

// The same credential in two slots has one identity within a site. No raw
// credential or key suffix is required for the persistent counter.
func OmniKeyHash(site int, key string) string {
	hash := sha256.Sum256([]byte("lemonhub/omni-usage/v1\x00" + strconv.Itoa(site) + "\x00" + key))
	return hex.EncodeToString(hash[:])
}

type meterKey struct{}
type omniMeter struct {
	site   int
	record func(OmniSubmission)
}

func WithOmniMeter(ctx context.Context, site int, record func(OmniSubmission)) context.Context {
	return context.WithValue(ctx, meterKey{}, omniMeter{site: site, record: record})
}

func meterFrom(ctx context.Context) omniMeter {
	meter, _ := ctx.Value(meterKey{}).(omniMeter)
	return meter
}

func (m omniMeter) submit(at time.Time, key, text string, data []byte, failed bool) {
	// Accounting has no authority to change the moderation result.
	defer func() { _ = recover() }()
	entry := OmniSubmission{SiteID: m.site, KeyHash: OmniKeyHash(m.site, key),
		Day: at.UTC().Truncate(24 * time.Hour).Unix(), Failed: failed}
	if !failed {
		// OpenAI's standard moderation response omits usage. Some compatible
		// providers explicitly return the input count. Ignore malformed usage
		// independently from the result parser.
		usage := gjson.GetBytes(data, "usage")
		count := usage.Get("input_tokens")
		if !count.Exists() {
			count = usage.Get("prompt_tokens")
		}
		if n, err := strconv.ParseInt(count.Raw, 10, 64); err == nil && n > 0 && n <= maxRequestBytes {
			entry.ReportedTokens = n
		}
	}
	if entry.ReportedTokens == 0 {
		entry.Input = text
	}
	m.record(entry)
}
