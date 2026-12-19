package model

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func storedRiskEvent(t *testing.T, requestID string) RiskEvent {
	t.Helper()
	var row RiskEvent
	require.NoError(t, DB.Where("request_id = ?", requestID).Take(&row).Error)
	return row
}

func TestContentRiskEnforcementAuthenticatesAllChunks(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	cfg.Enabled = false
	body := bytes.Repeat([]byte("synthetic"), riskChunkSize/9+1)
	require.NoError(t, RecordRiskEvent(t.Context(), &e, body, cfg))
	row := storedRiskEvent(t, e.RequestID)
	require.Equal(t, "saved", row.EvidenceStatus)
	cfg.Enabled = true
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", strings.Repeat("x", 32))
	require.ErrorIs(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, "confirm", "", cfg), ErrRiskEvidenceUnavailable)
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", evidenceTestKey+",")
	got, err := RiskEvidence(0, row.ID, 9, false)
	require.NoError(t, err)
	require.True(t, bytes.Equal(body, got))

	// The tail is absent even though the first page remains readable.
	require.NoError(t, DB.Where("event_id = ? AND part = ?", row.ID, 1).Delete(&riskChunk{}).Error)
	_, _, _, err = RiskEvidenceRange(0, row.ID, 9, 0, 128)
	require.NoError(t, err)
	for _, action := range []string{"confirm", "disable"} {
		require.ErrorIs(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, action, "", cfg), ErrRiskEvidenceUnavailable)
	}
	require.NoError(t, DB.Model(&row).Update("auto_pending", true).Error)
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	row = storedRiskEvent(t, e.RequestID)
	assert.False(t, row.AutoPending)
	assert.Equal(t, "verification_failed", row.EvidenceReason)
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Zero(t, account.Count)
	assert.Zero(t, account.DisabledEventID)
	require.Len(t, account.History, 1)
	assert.Equal(t, "evidence_unavailable", account.History[0].Action)
}

func TestContentRiskEvidenceBindingAndLegacyRotation(t *testing.T) {
	cfg, e := riskEventFixture(t)
	e.Result = "review"
	body := []byte("private synthetic data")
	require.NoError(t, RecordRiskEvent(t.Context(), &e, body, cfg))
	row := storedRiskEvent(t, e.RequestID)
	require.NoError(t, DB.Model(&row).Update("request_id", "different").Error)
	got, err := RiskEvidence(0, row.ID, 9, true)
	require.ErrorIs(t, err, ErrRiskEvidenceUnavailable)
	assert.Empty(t, got)
	// Simulate a v1 record from before the new binding and key rotation.
	legacy := evidenceCiphers()[0].Seal(nil, nil, body, []byte(fmt.Sprintf("evidence:v1:0:%d:0:%d", row.ID, len(body))))
	require.NoError(t, DB.Model(&row).Update("evidence_version", 0).Error)
	require.NoError(t, DB.Model(&riskChunk{}).Where("event_id = ? AND part = ?", row.ID, 0).Update("ciphertext", legacy).Error)
	t.Setenv("CONTENT_RISK_EVIDENCE_KEYS", strings.Repeat("x", 32)+","+evidenceTestKey)
	got, err = RiskEvidence(0, row.ID, 9, false)
	require.NoError(t, err)
	assert.Equal(t, body, got)
}

func TestContentRiskDispatchAndLateEvidenceMerge(t *testing.T) {
	cfg, e := riskEventFixture(t)
	ctx := t.Context()
	for _, order := range []string{"metadata_first", "metadata_last", "simultaneous"} {
		meta := e
		meta.Result, meta.RequestID, meta.Reason, meta.SentAt = "fault", order, "provider_unavailable", 200
		meta.Details = riskcfg.Result{Result: "fault"}
		late := e
		late.RequestID, late.Result = order, "late_hit"
		body := []byte("synthetic hit")
		writeMetadata := func() error { return RecordRiskEvent(ctx, &meta, []byte("not a hit"), cfg) }
		writeEvidence := func() error { return RecordRiskEvent(ctx, &late, body, cfg) }
		switch order {
		case "metadata_first":
			require.NoError(t, writeMetadata())
			row := storedRiskEvent(t, order)
			require.Equal(t, "none", row.EvidenceStatus)
			require.NoError(t, writeEvidence())
		case "metadata_last":
			require.NoError(t, writeEvidence())
			require.NoError(t, writeMetadata())
		default:
			var group sync.WaitGroup
			errs := make(chan error, 2)
			group.Go(func() { errs <- writeEvidence() })
			group.Go(func() { errs <- writeMetadata() })
			group.Wait()
			require.NoError(t, <-errs)
			require.NoError(t, <-errs)
		}
		require.NoError(t, MarkRiskSent(order, 300))
		row := storedRiskEvent(t, order)
		assert.Equal(t, "late_hit", row.Result)
		assert.Equal(t, meta.Reason, row.Reason)
		assert.Equal(t, meta.SentAt, row.SentAt)
		assert.Equal(t, "pending", row.Status)
		got, err := RiskEvidence(0, row.ID, 9, false)
		require.NoError(t, err)
		assert.Equal(t, body, got)
	}
	e.SentAt = 123
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("sent"), cfg))
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Zero(t, a.Count)
}

func TestContentRiskNoSelfActionOrPeerEnforcement(t *testing.T) {
	cfg, e := riskEventFixture(t)
	e.Result = "review"
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	row := storedRiskEvent(t, e.RequestID)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", e.UserID).Update("role", common.RoleAdminUser).Error)
	for _, action := range []string{"confirm", "disable", "false_positive", "note"} {
		assert.ErrorIs(t, ActOnRiskEvent(0, row.ID, e.UserID, common.RoleRootUser, action, "note", cfg), ErrRiskInvalid)
		assert.ErrorIs(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, action, "note", cfg), ErrRiskInvalid)
		assert.ErrorIs(t, ActOnRiskEvent(0, row.ID, 9, common.RoleSubSiteAdmin, action, "note", cfg), ErrRiskInvalid)
	}
	require.NoError(t, ActOnRiskEvent(0, row.ID, 9, common.RoleRootUser, "confirm", "reviewed", cfg))
}

func TestContentRiskReleaseFencesPendingAndDelayedWork(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	ctx := t.Context()
	old := e
	old.RequestID = "old"
	cfg.Enabled = false
	require.NoError(t, RecordRiskEvent(ctx, &old, []byte("pending"), cfg))
	pending := storedRiskEvent(t, old.RequestID)
	cfg.Enabled = true
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("trigger"), cfg))
	row := storedRiskEvent(t, e.RequestID)
	require.True(t, row.Disabled)
	require.NoError(t, DB.Model(&pending).Update("auto_pending", true).Error)
	require.NoError(t, ActOnRiskEvent(0, row.ID, 9, common.RoleAdminUser, "unban", "reviewed", cfg))
	assert.False(t, storedRiskEvent(t, old.RequestID).AutoPending)
	require.NoError(t, DB.Model(&pending).Update("auto_pending", true).Error)
	require.NoError(t, RunRiskJobs(ctx, 0, cfg))
	delayed := e
	delayed.RequestID, delayed.StartedAt = "late_write", time.Now().Add(-time.Minute).UnixMilli()
	require.NoError(t, RecordRiskEvent(ctx, &delayed, []byte("before release"), cfg))
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 1, a.Count)
	assert.Zero(t, a.DisabledEventID)
	require.NoError(t, ActOnRiskEvent(0, pending.ID, 9, common.RoleAdminUser, "confirm", "reviewed", cfg))
	a, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 2, a.Count)
	assert.Zero(t, a.DisabledEventID)
	e.RequestID = "new"
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("new hit"), cfg))
	a, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 3, a.Count)
	assert.Positive(t, a.DisabledEventID)
}

func TestContentRiskCorrectionOnlyFlagsRelevantBan(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 2
	for _, id := range []string{"prior", "trigger", "other"} {
		e.RequestID = id
		if id == "other" {
			e.Result = "review"
		}
		require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	}
	unrelated := storedRiskEvent(t, "other")
	require.NoError(t, ActOnRiskEvent(0, unrelated.ID, 9, common.RoleAdminUser, "false_positive", "", cfg))
	a, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.False(t, a.ReviewUnban)
	prior := storedRiskEvent(t, "prior")
	require.NoError(t, ActOnRiskEvent(0, prior.ID, 9, common.RoleAdminUser, "revoke", "", cfg))
	a, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.True(t, a.ReviewUnban)
	assert.Equal(t, 1, a.Count)
}

func TestContentRiskInterruptedMailIsNotReplayed(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	messages := riskMailSink(t, false)
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	var job riskMail
	require.NoError(t, DB.Where("recipient = ?", "user").Take(&job).Error)
	require.NoError(t, DB.Model(&job).Updates(map[string]any{"status": "sending", "next_attempt": 1, "attempts": 1}).Error)
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	require.NoError(t, DB.First(&job, job.ID).Error)
	require.Equal(t, "unknown", job.Status)
	require.NoError(t, deliverRiskMail(t.Context(), job))
	require.NoError(t, finishRiskMail(DB, job, "sent", 0))
	assert.Equal(t, "unknown", storedRiskEvent(t, e.RequestID).MailStatus)
	require.Len(t, messages, 1)
	assert.Contains(t, <-messages, "To: risk@example.invalid")
	require.Equal(t, "unknown", riskMailOutcome(io.EOF, 1))
	require.Equal(t, "unknown", riskMailOutcome(&net.OpError{Op: "read", Err: io.ErrUnexpectedEOF}, 1))
	require.Equal(t, "retry", riskMailOutcome(&textproto.Error{Code: 451}, 3))
	require.Equal(t, "failed", riskMailOutcome(&textproto.Error{Code: 451}, 4))
	require.Equal(t, "failed", riskMailOutcome(&textproto.Error{Code: 550}, 1))
}

func TestContentRiskChannelRecheckedForAutomaticConfirmation(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.Version, e.Version = 1, 1
	published, err := sealRiskSettings(0, cfg, false)
	require.NoError(t, err)
	require.NoError(t, DB.Create(&RiskConfigState{SiteID: 0, Version: 1, Published: published}).Error)
	off := false
	channel := Channel{Name: "synthetic", Key: "synthetic", ContentRiskEnabled: &off}
	require.NoError(t, DB.Create(&channel).Error)
	e.ChannelID = channel.Id
	// A published policy can remain unchanged while the route is disabled.
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	saved := storedRiskEvent(t, e.RequestID)
	require.False(t, saved.AutoPending)
	assert.Zero(t, saved.ConfirmedAt)
	require.NoError(t, DB.Model(&channel).Updates(map[string]any{"content_risk_enabled": true, "content_risk_policy": "replacement"}).Error)
	require.NoError(t, DB.Model(&saved).Update("auto_pending", true).Error)
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	assert.Zero(t, storedRiskEvent(t, e.RequestID).ConfirmedAt)
	require.NoError(t, DB.Model(&channel).Update("content_risk_policy", "").Error)
	e.RequestID = "new"
	require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("synthetic"), cfg))
	assert.Positive(t, storedRiskEvent(t, e.RequestID).ConfirmedAt)
}
