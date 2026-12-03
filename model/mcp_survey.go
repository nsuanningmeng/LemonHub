package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SurveyRewardEligible       = "eligible"
	SurveyRewardCredited       = "credited"
	SurveyRewardManual         = "previously_credited"
	MaxSurveyEvidenceBatchSize = 200
)

var (
	ErrSurveyInvalid     = errors.New("invalid survey campaign or evidence")
	ErrSurveyConflict    = errors.New("survey evidence or campaign conflicts with an existing record")
	ErrSurveyUnavailable = errors.New("verified survey reward unavailable")
	surveyCampaignKey    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// The administrator's stable campaign key makes a repeated setup request resolve
// to the same immutable campaign and fixed amount in internal wallet units.
type MCPSurveyCampaign struct {
	ID          int    `json:"id" gorm:"primaryKey"`
	CampaignKey string `json:"campaign_key" gorm:"type:varchar(64);not null;uniqueIndex"`
	Title       string `json:"title" gorm:"type:varchar(120);not null"`
	QuotaUnits  int    `json:"quota_units" gorm:"type:bigint;not null"`
	CreatedBy   int    `json:"created_by" gorm:"not null"`
	CreatedAt   int64  `json:"created_at" gorm:"type:bigint;not null"`
	EndsAt      int64  `json:"ends_at" gorm:"type:bigint"`
	ClosedAt    int64  `json:"closed_at,omitempty" gorm:"type:bigint"`
}

func (campaign *MCPSurveyCampaign) active(now int64) bool {
	return campaign.ClosedAt == 0 && campaign.EndsAt > now
}

// Discovery fails closed for missing campaigns and legacy campaigns without a deadline.
func MCPSurveyCampaignActive(ctx context.Context, id int) (bool, error) {
	if id <= 0 {
		return false, nil
	}
	var campaign MCPSurveyCampaign
	lookup := DB.WithContext(ctx).Select("ends_at", "closed_at").Where("id = ?", id).Limit(1).Find(&campaign)
	return lookup.Error == nil && campaign.active(common.GetTimestamp()), lookup.Error
}

// The evidence row is the durable award ledger. Neither member of the verified
// binding may be reused within a campaign. The exact opaque provider ID is
// hashed so case-insensitive database collations cannot change its identity.
type MCPSurveyEvidence struct {
	ArchivedAt     int64  `json:"-" gorm:"type:bigint;default:0;not null"`
	ID             int    `json:"receipt_id" gorm:"primaryKey"`
	CampaignID     int    `json:"campaign_id" gorm:"not null;uniqueIndex:idx_survey_account,priority:1;uniqueIndex:idx_survey_submission,priority:1"`
	UserID         int    `json:"user_id" gorm:"index;not null;uniqueIndex:idx_survey_account,priority:2"`
	SubmissionHash string `json:"-" gorm:"type:char(64);not null;uniqueIndex:idx_survey_submission,priority:2"`
	Status         string `json:"status" gorm:"type:varchar(24);not null"`
	ImportedBy     int    `json:"-" gorm:"not null"`
	CreatedAt      int64  `json:"-" gorm:"type:bigint;not null"`
	SettledBy      int    `json:"-" gorm:"not null"`
	SettledAt      int64  `json:"settled_at,omitempty" gorm:"type:bigint;not null"`
	CredentialID   int    `json:"-" gorm:"not null"`
}

type SurveyEvidenceInput struct {
	UserID             int    `json:"user_id"`
	SubmissionID       string `json:"submission_id"`
	PreviouslyCredited *bool  `json:"previously_credited"`
}

func CreateMCPSurveyCampaign(ctx context.Context, actorID int, authVersion int64, key, title string, quotaUnits int, endsAt int64) (*MCPSurveyCampaign, error) {
	title = strings.TrimSpace(title)
	if actorID <= 0 || !surveyCampaignKey.MatchString(key) || title == "" || utf8.RuneCountInString(title) > 120 ||
		strings.IndexFunc(title, unicode.IsControl) >= 0 || quotaUnits <= 0 || quotaUnits > common.MaxWalletQuota || endsAt <= 0 {
		return nil, ErrSurveyInvalid
	}
	campaign := MCPSurveyCampaign{CampaignKey: key, Title: title, QuotaUnits: quotaUnits, CreatedBy: actorID, EndsAt: endsAt}
	var stored MCPSurveyCampaign
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := mcpOwner(lockForUpdate(tx), actorID, common.RoleRootUser, authVersion); err != nil {
			return err
		}
		if endsAt > common.GetTimestamp() {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&campaign).Error; err != nil {
				return err
			}
		}
		if err := lockForUpdate(tx).Where("campaign_key = ?", key).First(&stored).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSurveyInvalid
			}
			return err
		}
		if stored.Title != title || stored.QuotaUnits != quotaUnits || stored.CreatedBy != actorID {
			return ErrSurveyConflict
		}
		if stored.EndsAt == endsAt {
			return nil
		}
		// An explicit deadline can activate a pre-upgrade campaign once, using
		// its original evidence and paid receipts. No dated campaign can reopen.
		if stored.EndsAt != 0 || stored.ClosedAt != 0 {
			return ErrSurveyConflict
		}
		if endsAt <= common.GetTimestamp() {
			return ErrSurveyInvalid
		}
		return tx.Model(&stored).Update("ends_at", endsAt).Error
	})
	return &stored, err
}

func EndMCPSurveyCampaign(ctx context.Context, actorID int, authVersion int64, campaignID int) error {
	if campaignID <= 0 {
		return ErrSurveyInvalid
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := mcpOwner(lockForUpdate(tx), actorID, common.RoleRootUser, authVersion); err != nil {
			return err
		}
		var campaign MCPSurveyCampaign
		if err := lockForUpdate(tx).First(&campaign, campaignID).Error; err != nil {
			return err
		}
		if campaign.ClosedAt != 0 {
			return nil
		}
		return tx.Model(&campaign).Update("closed_at", common.GetTimestamp()).Error
	})
}

func surveySubmissionHash(submission string) (string, error) {
	if submission == "" || utf8.RuneCountInString(submission) > 128 || strings.TrimSpace(submission) != submission ||
		strings.IndexFunc(submission, unicode.IsControl) >= 0 || !utf8.ValidString(submission) {
		return "", ErrSurveyInvalid
	}
	hash := sha256.Sum256([]byte(submission))
	return hex.EncodeToString(hash[:]), nil
}

// Only trusted, authenticated administrators import independently verified
// bindings. A complete batch either commits or leaves every binding unchanged.
func ImportMCPSurveyEvidence(ctx context.Context, campaignID, actorID int, authVersion int64, entries []SurveyEvidenceInput) error {
	if campaignID <= 0 || actorID <= 0 || len(entries) == 0 || len(entries) > MaxSurveyEvidenceBatchSize {
		return ErrSurveyInvalid
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := mcpOwner(lockForUpdate(tx), actorID, common.RoleRootUser, authVersion); err != nil {
			return err
		}
		var campaign MCPSurveyCampaign
		if err := lockForUpdate(tx).First(&campaign, campaignID).Error; err != nil {
			return err
		}
		if !campaign.active(common.GetTimestamp()) {
			return ErrSurveyUnavailable
		}
		for _, entry := range entries {
			hash, err := surveySubmissionHash(entry.SubmissionID)
			if err != nil || entry.UserID <= 0 || entry.PreviouslyCredited == nil {
				return ErrSurveyInvalid
			}
			if err := requireMainRewardUser(lockForUpdate(tx), entry.UserID); err != nil {
				return err
			}

			var existing []MCPSurveyEvidence
			if err := lockForUpdate(tx).Where("campaign_id = ? AND (user_id = ? OR submission_hash = ?)", campaignID, entry.UserID, hash).Find(&existing).Error; err != nil {
				return err
			}
			if len(existing) == 0 {
				row := MCPSurveyEvidence{CampaignID: campaignID, UserID: entry.UserID, SubmissionHash: hash, ImportedBy: actorID, Status: SurveyRewardEligible}
				if *entry.PreviouslyCredited {
					row.Status, row.SettledBy, row.SettledAt = SurveyRewardManual, actorID, common.GetTimestamp()
				}
				if err := tx.Create(&row).Error; err != nil {
					return err
				}
				continue
			}
			if len(existing) != 1 || existing[0].ArchivedAt != 0 || existing[0].UserID != entry.UserID || existing[0].SubmissionHash != hash {
				return ErrSurveyConflict
			}
			if !*entry.PreviouslyCredited || existing[0].Status == SurveyRewardManual {
				continue
			}
			// A manual credit reported after we already credited the wallet
			// needs reconciliation by the administrator, not a second payment.
			if existing[0].Status != SurveyRewardEligible {
				return ErrSurveyConflict
			}
			updated := tx.Model(&existing[0]).Where("status = ?", SurveyRewardEligible).
				Updates(map[string]any{"status": SurveyRewardManual, "settled_at": common.GetTimestamp(), "settled_by": actorID})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return ErrSurveyConflict
			}
		}
		if !campaign.active(common.GetTimestamp()) {
			return ErrSurveyUnavailable
		}
		return nil
	})
}

func GrantMCPSurveyReward(ctx context.Context, credential *MCPCredential, userID int, submissionID string) (*MCPSurveyEvidence, int, bool, error) {
	hash, err := surveySubmissionHash(submissionID)
	if err != nil || userID <= 0 || !credential.Allows(mcpGrantScope) || credential.OwnerRole != common.RoleRootUser ||
		credential.ID <= 0 || credential.SurveyCampaignID <= 0 || credential.accessProof == "" {
		return nil, 0, false, ErrSurveyUnavailable
	}
	campaignID, actorID := credential.SurveyCampaignID, credential.OwnerID
	var row MCPSurveyEvidence
	var campaign MCPSurveyCampaign
	var cacheGeneration string
	var newCredit bool
	err = DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Use the same owner-before-credential lock order as issuance. A grant
		// and a credential revocation or account demotion serialize at the ledger.
		if _, err := mcpOwner(lockForUpdate(tx), actorID, common.RoleRootUser, credential.OwnerAuthVersion); err != nil {
			return err
		}
		current, err := credential.liveAccess(lockForUpdate(tx))
		if err != nil {
			return err
		}
		if !current.Allows(mcpGrantScope) || current.Allows(MCPDashboardAPIScope) {
			return ErrSurveyUnavailable
		}
		if err := lockForUpdate(tx).First(&campaign, campaignID).Error; err != nil {
			return err
		}
		if !campaign.active(common.GetTimestamp()) || current.SurveyGrantEndsAt != campaign.EndsAt {
			return ErrSurveyUnavailable
		}
		// Hard deletion and verified evidence import both lock the account
		// before its evidence row.
		var recipient User
		account := lockForUpdate(tx).Select("id", "site_id", "status").Where("id = ?", userID).Limit(1).Find(&recipient)
		if account.Error != nil {
			return account.Error
		}
		if account.RowsAffected == 0 {
			return ErrSurveyUnavailable
		}
		lookup := lockForUpdate(tx).Where("campaign_id = ? AND user_id = ? AND submission_hash = ?", campaignID, userID, hash).Limit(1).Find(&row)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 || row.ArchivedAt != 0 {
			return ErrSurveyUnavailable
		}
		if row.Status == SurveyRewardManual || row.Status == SurveyRewardCredited {
			now := common.GetTimestamp()
			if !campaign.active(now) || min(current.ExpiresAt, current.OAuthAccessExpiresAt) <= now {
				return ErrSurveyUnavailable
			}
			return nil
		}
		if row.Status != SurveyRewardEligible || recipient.SiteId != 0 || recipient.Status != common.UserStatusEnabled {
			return ErrSurveyUnavailable
		}

		row.SettledAt = common.GetTimestamp()
		result := tx.Model(&row).Where("status = ?", SurveyRewardEligible).
			Updates(map[string]any{"status": SurveyRewardCredited, "settled_at": row.SettledAt, "settled_by": actorID, "credential_id": current.ID})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrSurveyUnavailable
		}
		if err := creditTopUpQuota(tx, userID, campaign.QuotaUnits, nil, &cacheGeneration); err != nil {
			return err
		}
		row.Status, row.SettledBy, row.CredentialID = SurveyRewardCredited, actorID, current.ID
		now := common.GetTimestamp()
		if !campaign.active(now) || min(current.ExpiresAt, current.OAuthAccessExpiresAt) <= now {
			return ErrSurveyUnavailable
		}
		newCredit = true
		return nil
	})
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrMCPCredentialInvalid) || errors.Is(err, ErrRewardUserUnavailable) {
			return nil, 0, false, ErrSurveyUnavailable
		}
		return nil, 0, false, err
	}
	if newCredit {
		syncCreditUserQuotaCache(userID, campaign.QuotaUnits, "survey reward", cacheGeneration)
	}
	return &row, campaign.QuotaUnits, newCredit, nil
}
