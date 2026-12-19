package riskgate

import (
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/riskengine"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOmniMeterDrainsConcurrentSubmissionsAndRecoversAfterStorageError(t *testing.T) {
	const site, day = 913, 1730419200
	db, _ := sessionFixture(t, site)
	item := riskengine.OmniSubmission{SiteID: site, Day: day, KeyHash: riskengine.OmniKeyHash(site, "fixture"), Input: "hello"}
	// A failed write must neither stop the next worker nor look like zero usage.
	before := Stats(site)["omni_meter_errors"]
	enqueueOmni(item)
	require.NoError(t, Drain(t.Context()))
	require.Equal(t, before+1, Stats(site)["omni_meter_errors"])
	require.NoError(t, db.AutoMigrate(&model.RiskOmniDaily{}))
	var send sync.WaitGroup
	for range 32 {
		send.Go(func() {
			entry := item
			enqueueOmni(entry)
			entry.Failed = true
			enqueueOmni(entry)
			entry.Failed = false
			entry.Input = ""
			enqueueOmni(entry)
			entry.ReportedTokens = 99
			enqueueOmni(entry)
		})
	}
	send.Wait()
	require.NoError(t, Drain(t.Context()))
	rows, err := model.ListRiskOmniDaily(t.Context(), site, day)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, model.RiskOmniDaily{
		SiteID: site, Day: day, KeyHash: item.KeyHash, Calls: 128, ReportedCalls: 32, ReportedTokens: 32 * 99,
		FailedCalls: 32, FailedTokens: 32, EstimatedTokens: 32, UncountedCalls: 32,
	}, rows[0])
	assert.Equal(t, before+1, Stats(site)["omni_meter_errors"])
}

func TestOmniEstimateLongInputRespectsUTF8Boundaries(t *testing.T) {
	left := strings.Repeat("本", 2730)
	assert.Equal(t, estimateOmni(left)+estimateOmni("🍋测试"), estimateOmni(left+"🍋测试"))
	assert.Positive(t, estimateOmni(left))
}
