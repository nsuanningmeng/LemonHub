package model

import (
	"os"
	"testing"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestContentRiskDisabledPublicationFencesQueuedEvents(t *testing.T) {
	cfg, hit := riskEventFixture(t)
	t.Setenv("CONTENT_RISK_CONFIG_KEYS", "synthetic-test-configuration-key-00001")
	for i := range cfg.Nodes {
		cfg.Nodes[i].Enabled = true
		cfg.Nodes[i].Keys = []string{"synthetic-node-key-1234"}
	}
	ctx := t.Context()
	require.NoError(t, WriteRiskConfig(ctx, 0, 1, "publish", cfg, 0))
	active, err := GetRiskConfig(ctx, 0)
	require.NoError(t, err)
	hit.Version = active.Version
	off := active
	off.Enabled = false
	require.NoError(t, WriteRiskConfig(ctx, 0, 1, "draft", off, 0))
	before := riskcfg.Event{UserID: hit.UserID, RequestID: "before", Result: "pass", Version: active.Version}
	require.NoError(t, RecordRiskEvent(ctx, &before, nil, active))
	history := storedRiskEvent(t, before.RequestID)

	// A worker may still hold the previous enabled policy and even a
	// confirmed result when the operator publishes the stop.
	require.NoError(t, WriteRiskConfig(ctx, 0, 1, "publish", off, 0))
	for _, result := range []string{"block", "observe_hit", "late_hit", "review"} {
		e := hit
		e.RequestID, e.Result = result, result
		require.NoError(t, RecordRiskEvent(ctx, &e, []byte("must not be stored"), active))
	}
	for _, result := range []string{"fault", "timeout", "pass", "account_limit", "upstream"} {
		e := riskcfg.Event{UserID: hit.UserID, RequestID: result, Result: result}
		require.NoError(t, RecordRiskEvent(ctx, &e, nil, riskcfg.Config{}))
	}
	other := riskcfg.Event{SiteID: 7, UserID: 42, RequestID: "other", Result: "pass"}
	require.NoError(t, RecordRiskEvent(ctx, &other, nil, riskcfg.Config{}))
	assert.Equal(t, other.RequestID, storedRiskEvent(t, other.RequestID).RequestID)

	_, count, err := ListRiskEvents(0, nil, 0, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)
	assert.Equal(t, history, storedRiskEvent(t, before.RequestID))
	var chunks int64
	require.NoError(t, DB.Model(&riskChunk{}).Count(&chunks).Error)
	assert.Zero(t, chunks)
	require.NoError(t, WriteRiskConfig(ctx, 0, 1, "rollback", riskcfg.Config{Version: active.Version + 1}, active.Version))
	after := riskcfg.Event{UserID: hit.UserID, RequestID: "after", Result: "fault"}
	require.NoError(t, RecordRiskEvent(ctx, &after, nil, riskcfg.Config{}))
	assert.Equal(t, after.Result, storedRiskEvent(t, after.RequestID).Result)
}

// PostgreSQL cannot row-lock a missing publication. Interleave the first
// publish immediately after the worker observes the unconfigured site.
func TestContentRiskFirstPublicationWhileWriting(t *testing.T) {
	if os.Getenv("POSTGRES_RISK_TEST_DSN") == "" {
		t.Skip("requires the isolated PostgreSQL fixture")
	}
	cfg, e := riskEventFixture(t)
	cfg.Enabled = false
	published := false
	require.NoError(t, DB.Callback().Query().After("gorm:query").Register("test:first_publication", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*RiskConfigState); ok && !published && tx.RowsAffected == 0 {
			published = true
			tx.AddError(WriteRiskConfig(t.Context(), 0, 1, "publish", cfg, 0))
		}
	}))
	e.Result = "upstream"
	require.NoError(t, RecordRiskEvent(t.Context(), &e, nil, riskcfg.Config{}))
	require.True(t, published)
	_, count, err := ListRiskEvents(0, nil, 0, 10)
	require.NoError(t, err)
	assert.Zero(t, count)
}
