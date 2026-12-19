package model

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
)

func TestContentRiskOmniDailyUpgradePreservesPolicyAndEvidence(t *testing.T) {
	cfg, hit := riskEventFixture(t)
	ctx := t.Context()
	// The previous release had the same risk tables except for this ledger.
	// Its policy and score JSON omitted all current-turn fields.
	require.NoError(t, DB.Migrator().DropTable(&RiskOmniDaily{}))
	t.Setenv("CONTENT_RISK_CONFIG_KEYS", "synthetic-test-configuration-key-00001")
	for i := range cfg.Nodes {
		cfg.Nodes[i].Enabled = true
		cfg.Nodes[i].Keys = []string{"synthetic-node-key-" + cfg.Nodes[i].ID}
	}
	require.NoError(t, WriteRiskConfig(ctx, 0, 1, "publish", cfg, 0))
	var before RiskConfigState
	require.NoError(t, DB.Take(&before).Error)
	require.NotContains(t, string(before.Published), "synthetic-node-key-")
	body := []byte("history\n本轮请求")
	cfg.Version, hit.Version, hit.Result = before.Version, before.Version, "review"
	hit.Details = riskcfg.Result{Result: hit.Result, Hits: []string{hit.Direction}, Scores: []riskcfg.Score{
		{Direction: hit.Direction, Provider: "omni", Category: "sexual", Value: .8, End: len(body)},
	}}
	require.NoError(t, RecordRiskEvent(ctx, &hit, body, cfg))
	for range 2 {
		require.NoError(t, DB.AutoMigrate(append(RiskConfigTables(), RiskEventTables()...)...))
	}

	var after RiskConfigState
	require.NoError(t, DB.Take(&after).Error)
	assert.Equal(t, before, after)
	active, err := GetRiskConfig(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, cfg.Nodes, active.Nodes)
	require.Len(t, active.Policies, 1)
	assert.False(t, active.Policies[0].OmniCurrentTurn)
	event := storedRiskEvent(t, hit.RequestID)
	assert.Equal(t, hit.Details, event.Details)
	evidence, err := RiskEvidence(0, event.ID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, body, evidence)
	// Historical scores cannot identify actual attempts, retries, or keys.
	var count int64
	require.NoError(t, DB.Model(&RiskOmniDaily{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestContentRiskOmniDailyConcurrentUsageSurvivesMigration(t *testing.T) {
	riskEventFixture(t)
	ctx := t.Context()
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).Unix()
	key := strings.Repeat("ab", 32)
	// Independent gateways can race both to create and to update the same row.
	var writers errgroup.Group
	for _, row := range []RiskOmniDaily{
		{Day: day, KeyHash: key, Calls: 1, ReportedCalls: 1, ReportedTokens: 5_000_000_000},
		{Day: day, KeyHash: strings.ToUpper(key), Calls: 2, ReportedCalls: 2, ReportedTokens: 31},
		{Day: day, KeyHash: key, Calls: 2, EstimatedTokens: 53},
		{Day: day, KeyHash: key, Calls: 1, FailedCalls: 1, FailedTokens: 17},
		{Day: day, KeyHash: key, Calls: 1, UncountedCalls: 1},
	} {
		writers.Go(func() error { return AddRiskOmniDaily(ctx, row) })
	}
	require.NoError(t, writers.Wait())

	otherKey := RiskOmniDaily{Day: day, KeyHash: strings.Repeat("cd", 32), Calls: 1, EstimatedTokens: 21}
	otherSite := RiskOmniDaily{SiteID: 4, Day: day, KeyHash: key, Calls: 1, EstimatedTokens: 22}
	nextDay := RiskOmniDaily{Day: day + 86400, KeyHash: key, Calls: 1, EstimatedTokens: 23}
	for _, row := range []RiskOmniDaily{otherKey, otherSite, nextDay} {
		require.NoError(t, AddRiskOmniDaily(ctx, row))
	}
	require.NoError(t, DB.AutoMigrate(RiskEventTables()...))

	rows, err := ListRiskOmniDaily(ctx, 0, day)
	require.NoError(t, err)
	assert.Equal(t, []RiskOmniDaily{{
		Day: day, KeyHash: key, Calls: 7, ReportedCalls: 3, ReportedTokens: 5_000_000_031,
		EstimatedTokens: 53, FailedCalls: 1, FailedTokens: 17, UncountedCalls: 1,
	}, otherKey}, rows)
	for _, row := range []RiskOmniDaily{otherSite, nextDay} {
		rows, err := ListRiskOmniDaily(ctx, row.SiteID, row.Day)
		require.NoError(t, err)
		assert.Equal(t, []RiskOmniDaily{row}, rows)
	}
}

func TestContentRiskOmniDailyRejectsInvalidDeltas(t *testing.T) {
	riskEventFixture(t)
	ctx := t.Context()
	day := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).Unix()
	key := strings.Repeat("ab", 32)
	for i, row := range []RiskOmniDaily{
		{SiteID: -1, Day: day, KeyHash: key, Calls: 1},
		{Day: day + 1, KeyHash: key, Calls: 1},
		{Day: day, KeyHash: "plaintext", Calls: 1},
		{Day: day, KeyHash: strings.Repeat("z", 64), Calls: 1},
		{Day: day, KeyHash: key},
		{Day: day, KeyHash: key, Calls: 1, EstimatedTokens: -1},
		{Day: day, KeyHash: key, Calls: 1, ReportedTokens: 1},
		{Day: day, KeyHash: key, Calls: 1, FailedTokens: 1},
		{Day: day, KeyHash: key, Calls: 1, UncountedCalls: 1, EstimatedTokens: 1},
		{Day: day, KeyHash: key, Calls: math.MaxInt64, FailedCalls: math.MaxInt64, ReportedCalls: 1},
	} {
		assert.ErrorIs(t, AddRiskOmniDaily(ctx, row), ErrRiskInvalid, "delta %d", i)
	}
	_, err := ListRiskOmniDaily(ctx, -1, day)
	assert.ErrorIs(t, err, ErrRiskInvalid)
	_, err = ListRiskOmniDaily(ctx, 0, day+1)
	assert.ErrorIs(t, err, ErrRiskInvalid)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	assert.ErrorIs(t, AddRiskOmniDaily(cancelled, RiskOmniDaily{Day: day, KeyHash: key, Calls: 1, EstimatedTokens: 7}), context.Canceled)
	var count int64
	require.NoError(t, DB.Model(&RiskOmniDaily{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestContentRiskOmniDailyCountersStayInInt64Range(t *testing.T) {
	riskEventFixture(t)
	ctx := t.Context()
	row := RiskOmniDaily{
		Day: time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC).Unix(), KeyHash: strings.Repeat("ab", 32),
		Calls: 1, ReportedCalls: 1, ReportedTokens: math.MaxInt64 - 1,
	}
	require.NoError(t, AddRiskOmniDaily(ctx, row))
	row.ReportedTokens = 2
	require.NoError(t, AddRiskOmniDaily(ctx, row))
	rows, err := ListRiskOmniDaily(ctx, 0, row.Day)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, int64(math.MaxInt64), rows[0].ReportedTokens)
	assert.EqualValues(t, 2, rows[0].ReportedCalls)
}
