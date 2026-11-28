package model

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPSurveyCreditRequiresAnExactBindingAndPaysOnce(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		setupRewardTestDB(t)
		checkMCPSurveyCredit(t)
	})
	t.Run("MySQL", func(t *testing.T) {
		db := setupRewardMySQLTestDB(t)
		t.Cleanup(func() {
			require.NoError(t, db.Migrator().DropTable(&MCPCredential{}, &MCPSurveyEvidence{}, &MCPSurveyCampaign{}))
		})
		require.NoError(t, db.AutoMigrate(&User{}))
		checkMCPSurveyCredit(t)
	})
}

func issueSurveyCredential(t *testing.T, owner User, campaignID int) *MCPCredential {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&MCPCredential{}))
	cred := &MCPCredential{OwnerID: owner.Id, OwnerRole: owner.Role, OwnerAuthVersion: owner.AuthVersion,
		Name: "survey", Scopes: MCPToolScopes{mcpGrantScope}, SurveyCampaignID: campaignID}
	_, err := IssueMCPCredential(t.Context(), cred, []string{mcpGrantScope})
	require.NoError(t, err)
	return cred
}

func createMCPSurveyRoot(t *testing.T) User {
	t.Helper()
	root := createReserveTestUser(t, 0)
	require.NoError(t, DB.Model(&root).Update("role", common.RoleRootUser).Error)
	return root
}

func checkMCPSurveyCredit(t *testing.T) {
	t.Helper()
	require.NoError(t, DB.AutoMigrate(&MCPSurveyCampaign{}, &MCPSurveyEvidence{}))
	ctx := context.Background()
	admin, first, second := createMCPSurveyRoot(t), createReserveTestUser(t, 4), createReserveTestUser(t, 5)
	campaign, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "spring", "Feedback", 7)
	require.NoError(t, err)
	retried, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "spring", "Feedback", 7)
	require.NoError(t, err)
	assert.Equal(t, campaign.ID, retried.ID)
	_, err = CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "spring", "Feedback", 8)
	require.ErrorIs(t, err, ErrSurveyConflict)
	otherCampaign, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "autumn", "Feedback", 12)
	require.NoError(t, err)

	cred := issueSurveyCredential(t, admin, campaign.ID)
	manual := false
	entry := SurveyEvidenceInput{UserID: first.Id, SubmissionID: "receipt-A", PreviouslyCredited: &manual}
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{entry, entry}))
	for _, input := range []struct {
		campaign, user int
		submission     string
	}{
		{campaign.ID, second.Id, entry.SubmissionID},
		{campaign.ID, first.Id, "receipt-a"},
		{otherCampaign.ID, first.Id, entry.SubmissionID},
	} {
		mismatched := *cred
		mismatched.SurveyCampaignID = input.campaign
		_, _, _, err := GrantMCPSurveyReward(ctx, &mismatched, input.user, input.submission)
		require.ErrorIs(t, err, ErrSurveyUnavailable)
	}
	type outcome struct {
		receipt *MCPSurveyEvidence
		units   int
		new     bool
		err     error
	}
	results := make(chan outcome, 2)
	for range 2 {
		go func() {
			row, units, credited, err := GrantMCPSurveyReward(ctx, cred, first.Id, entry.SubmissionID)
			results <- outcome{row, units, credited, err}
		}()
	}
	a, b := <-results, <-results
	require.NoError(t, a.err)
	require.NoError(t, b.err)
	assert.NotEqual(t, a.new, b.new)
	assert.Equal(t, a.receipt.ID, b.receipt.ID)
	assert.Equal(t, SurveyRewardCredited, b.receipt.Status)
	assert.Equal(t, 7, b.units)
	assert.Equal(t, 11, getUserQuotaFromDB(t, first.Id))
	assert.Equal(t, 5, getUserQuotaFromDB(t, second.Id))

	manual = true
	require.ErrorIs(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{entry}), ErrSurveyConflict)
}

func TestMCPSurveyImportReconcilesManualPaymentsAndCannotRebindEvidence(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&MCPSurveyCampaign{}, &MCPSurveyEvidence{}))
	ctx := context.Background()
	admin, first, second := createMCPSurveyRoot(t), createReserveTestUser(t, 5), createReserveTestUser(t, 9)
	campaign, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "survey", "Customer survey", 30)
	require.NoError(t, err)
	cred := issueSurveyCredential(t, admin, campaign.ID)
	paid, eligible := true, false
	firstEntry := SurveyEvidenceInput{UserID: first.Id, SubmissionID: "a", PreviouslyCredited: &eligible}
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{firstEntry}))

	secondEntry := SurveyEvidenceInput{UserID: second.Id, SubmissionID: "b", PreviouslyCredited: &paid}
	for _, bad := range []SurveyEvidenceInput{
		{UserID: first.Id, SubmissionID: "C", PreviouslyCredited: &eligible},
		{UserID: second.Id, SubmissionID: "a", PreviouslyCredited: &eligible},
		{UserID: first.Id, SubmissionID: "b", PreviouslyCredited: &eligible},
	} {
		require.ErrorIs(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{secondEntry, bad}), ErrSurveyConflict)
		var count int64
		require.NoError(t, DB.Model(&MCPSurveyEvidence{}).Count(&count).Error)
		assert.EqualValues(t, 1, count, "the complete batch must roll back on conflict")
	}
	firstEntry.PreviouslyCredited = &paid
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{firstEntry, secondEntry}))
	firstEntry.PreviouslyCredited = &eligible
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{firstEntry}))
	for _, entry := range []SurveyEvidenceInput{firstEntry, secondEntry} {
		row, _, credited, err := GrantMCPSurveyReward(ctx, cred, entry.UserID, entry.SubmissionID)
		require.NoError(t, err)
		assert.False(t, credited)
		assert.Equal(t, SurveyRewardManual, row.Status)
	}
	assert.Equal(t, 5, getUserQuotaFromDB(t, first.Id))
	assert.Equal(t, 9, getUserQuotaFromDB(t, second.Id))
}

func TestMCPSurveyCreditFailureLeavesEvidenceEligible(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&MCPSurveyCampaign{}, &MCPSurveyEvidence{}))
	ctx := context.Background()
	admin := createMCPSurveyRoot(t)
	user := createReserveTestUser(t, common.MaxWalletQuota-3)
	campaign, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "may", "May feedback", 4)
	require.NoError(t, err)
	cred := issueSurveyCredential(t, admin, campaign.ID)
	previouslyCredited := false
	entry := SurveyEvidenceInput{UserID: user.Id, SubmissionID: "may-42", PreviouslyCredited: &previouslyCredited}
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{entry}))

	_, _, _, err = GrantMCPSurveyReward(ctx, cred, user.Id, entry.SubmissionID)
	require.ErrorIs(t, err, ErrTopUpQuotaLimitExceeded)
	assert.Equal(t, common.MaxWalletQuota-3, getUserQuotaFromDB(t, user.Id))
	var row MCPSurveyEvidence
	require.NoError(t, DB.Where("user_id = ?", user.Id).First(&row).Error)
	assert.Equal(t, SurveyRewardEligible, row.Status)
	assert.Zero(t, row.CredentialID)

	require.NoError(t, DB.Model(&user).Update("status", common.UserStatusDisabled).Error)
	_, _, _, err = GrantMCPSurveyReward(ctx, cred, user.Id, entry.SubmissionID)
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	require.NoError(t, DB.Model(&user).Updates(map[string]any{"quota": 2, "status": common.UserStatusEnabled, "site_id": 8}).Error)
	_, _, _, err = GrantMCPSurveyReward(ctx, cred, user.Id, entry.SubmissionID)
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	require.NoError(t, DB.Model(&user).Update("site_id", 0).Error)
	_, _, credited, err := GrantMCPSurveyReward(ctx, cred, user.Id, entry.SubmissionID)
	require.NoError(t, err)
	assert.True(t, credited)
	assert.Equal(t, 6, getUserQuotaFromDB(t, user.Id))
	require.NoError(t, DB.First(&row, row.ID).Error)
	assert.Equal(t, admin.Id, row.SettledBy)
	assert.Equal(t, cred.ID, row.CredentialID)
}

func TestMCPSurveyCampaignAmountAndPriorCreditMustBeExplicit(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&MCPSurveyCampaign{}, &MCPSurveyEvidence{}))
	ctx := context.Background()
	admin, user := createMCPSurveyRoot(t), createReserveTestUser(t, 0)
	for _, amount := range []int{-1, 0, common.MaxWalletQuota + 1} {
		_, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "first", "Feedback", amount)
		require.ErrorIs(t, err, ErrSurveyInvalid)
	}
	campaign, err := CreateMCPSurveyCampaign(ctx, admin.Id, admin.AuthVersion, "first", "Feedback", common.MaxWalletQuota)
	require.NoError(t, err)
	cred := issueSurveyCredential(t, admin, campaign.ID)
	eligible := false
	for _, entry := range []SurveyEvidenceInput{
		{UserID: user.Id, SubmissionID: "42"},
		{UserID: user.Id, SubmissionID: "", PreviouslyCredited: &eligible},
		{UserID: user.Id, SubmissionID: strings.Repeat("x", 129), PreviouslyCredited: &eligible},
		{UserID: user.Id, SubmissionID: "42\n", PreviouslyCredited: &eligible},
	} {
		require.ErrorIs(t, ImportMCPSurveyEvidence(ctx, campaign.ID, admin.Id, admin.AuthVersion, []SurveyEvidenceInput{entry}), ErrSurveyInvalid)
	}
	_, _, _, err = GrantMCPSurveyReward(ctx, cred, user.Id, "42")
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	assert.Zero(t, getUserQuotaFromDB(t, user.Id))
}

func TestMCPSurveySettlementRevalidatesAuthorityAndPreservesWallet(t *testing.T) {
	setupRewardTestDB(t)
	require.NoError(t, DB.AutoMigrate(&MCPSurveyCampaign{}, &MCPSurveyEvidence{}))
	owner := createMCPSurveyRoot(t)
	recipient := createReserveTestUser(t, 10)
	ctx := t.Context()
	campaign, err := CreateMCPSurveyCampaign(ctx, owner.Id, owner.AuthVersion, "review", "Verified", 4)
	require.NoError(t, err)
	cred := issueSurveyCredential(t, owner, campaign.ID)
	manual := false
	entry := SurveyEvidenceInput{UserID: recipient.Id, SubmissionID: "accepted-37", PreviouslyCredited: &manual}
	require.NoError(t, ImportMCPSurveyEvidence(ctx, campaign.ID, owner.Id, owner.AuthVersion, []SurveyEvidenceInput{entry}))

	require.NoError(t, DB.Model(&owner).UpdateColumn("role", common.RoleAdminUser).Error)
	_, _, _, err = GrantMCPSurveyReward(ctx, cred, recipient.Id, entry.SubmissionID)
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	manual = true
	require.ErrorIs(t, ImportMCPSurveyEvidence(ctx, campaign.ID, owner.Id, owner.AuthVersion, []SurveyEvidenceInput{entry}), ErrMCPCredentialInvalid)
	_, err = CreateMCPSurveyCampaign(ctx, owner.Id, owner.AuthVersion, "changed", "Changed", 2)
	require.ErrorIs(t, err, ErrMCPCredentialInvalid)

	require.NoError(t, DB.Model(&owner).UpdateColumn("role", common.RoleRootUser).Error)
	require.NoError(t, RevokeMCPCredential(ctx, owner.Id, cred.ID))
	_, _, _, err = GrantMCPSurveyReward(ctx, cred, recipient.Id, entry.SubmissionID)
	require.ErrorIs(t, err, ErrSurveyUnavailable)
	var stored MCPSurveyEvidence
	require.NoError(t, DB.Where("campaign_id = ? AND user_id = ?", campaign.ID, recipient.Id).First(&stored).Error)
	assert.Equal(t, SurveyRewardEligible, stored.Status)
	assert.Zero(t, stored.CredentialID)
	assert.Equal(t, 10, getUserQuotaFromDB(t, recipient.Id))

	newCred := issueSurveyCredential(t, owner, campaign.ID)
	useUserCacheMiniRedis(t)
	require.NoError(t, populateUserCache(recipient))
	first, _, paid, err := GrantMCPSurveyReward(ctx, newCred, recipient.Id, entry.SubmissionID)
	require.NoError(t, err)
	assert.True(t, paid)
	second, _, paid, err := GrantMCPSurveyReward(ctx, newCred, recipient.Id, entry.SubmissionID)
	require.NoError(t, err)
	assert.False(t, paid)
	assert.Equal(t, first, second)
	cached, err := getUserQuotaCache(recipient.Id)
	require.NoError(t, err)
	assert.Equal(t, 14, cached)
	assert.Equal(t, 14, getUserQuotaFromDB(t, recipient.Id))
}
