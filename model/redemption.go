package model

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

type Redemption struct {
	Id     int    `json:"id"`
	SiteId int    `json:"site_id" gorm:"type:int;default:0;index"` // white-label sub-site (0 = main site)
	UserId int    `json:"user_id"`
	Key    string `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status int    `json:"status" gorm:"default:1"`
	Name   string `json:"name" gorm:"index"`
	Quota  int    `json:"quota" gorm:"default:100"`
	// CostAmount is how much (厘) was debited from the owning sub-site's wallet when this
	// code was generated. On void, exactly this amount is refunded (原路退). 0 for main-site codes.
	CostAmount   int64          `json:"cost_amount" gorm:"type:bigint;default:0"`
	CreatedTime  int64          `json:"created_time" gorm:"bigint"`
	RedeemedTime int64          `json:"redeemed_time" gorm:"bigint"`
	Count        int            `json:"count" gorm:"-:all"` // only for api request
	UsedUserId   int            `json:"used_user_id"`
	DeletedAt    gorm.DeletedAt `gorm:"index"`
	ExpiredTime  int64          `json:"expired_time" gorm:"bigint"` // 过期时间，0 表示不过期
	CanVoid      *bool          `json:"can_void,omitempty" gorm:"-"`
}

func GetAllRedemptions(startIdx int, num int, siteScope int) (redemptions []*Redemption, total int64, err error) {
	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&Redemption{})
	if siteScope != SiteScopeAll {
		query = query.Where("site_id = ?", siteScope)
	}

	// 获取总数
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func SearchRedemptions(keyword string, status string, startIdx int, num int, siteScope int) (redemptions []*Redemption, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&Redemption{})

	// Only try to convert to ID if the string represents a valid integer.
	// Explicit parentheses keep the OR grouped so the site_id filter below ANDs against
	// the WHOLE disjunction — a numeric search can never escape its site scope, without
	// relying on GORM's implicit grouping of OR expressions.
	if keyword != "" {
		if id, err := strconv.Atoi(keyword); err == nil {
			query = query.Where("(id = ? OR name LIKE ?)", id, keyword+"%")
		} else {
			query = query.Where("name LIKE ?", keyword+"%")
		}
	}

	if status != "" {
		now := common.GetTimestamp()
		switch status {
		case "expired":
			query = query.Where(
				"status = ? AND expired_time != 0 AND expired_time < ?",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusEnabled):
			query = query.Where(
				"status = ? AND (expired_time = 0 OR expired_time >= ?)",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusDisabled):
			query = query.Where("status = ?", common.RedemptionCodeStatusDisabled)
		case strconv.Itoa(common.RedemptionCodeStatusUsed):
			query = query.Where("status = ?", common.RedemptionCodeStatusUsed)
		}
	}

	if siteScope != SiteScopeAll {
		query = query.Where("site_id = ?", siteScope)
	}

	// Get total count
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated data
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func GetRedemptionById(id int) (*Redemption, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	var err error = nil
	err = DB.First(&redemption, "id = ?", id).Error
	return &redemption, err
}

func Redeem(key string, userId int) (int, error) {
	if key == "" {
		return 0, errors.New("未提供兑换码")
	}
	if userId <= 0 {
		return 0, errors.New("无效的 user id")
	}
	siteID, err := GetUserSiteId(userId)
	if err != nil {
		return 0, ErrRedeemFailed
	}
	return RedeemForSite(key, userId, siteID)
}

// Bearer codes are present in SQL parameters on insertion and lookup. Never
// include them in ORM traces, even when database debug logging is enabled.
func redemptionSecretDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: db.Logger.LogMode(gormlogger.Silent)})
}

func (redemption *Redemption) Insert() error {
	return sanitizeDBError(redemptionSecretDB(DB).Create(redemption).Error)
}

var ErrRedemptionEditUnavailable = errors.New("redemption code cannot be edited in its current state")

// EditRedemption reads the current row under the same lock as Redeem and VoidRedemption.
// A dashboard edit must never restore a spent code or overwrite its redemption history.
func EditRedemption(ctx context.Context, edit Redemption, siteScope int, statusOnly bool) (*Redemption, error) {
	var current Redemption
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		query := lockForUpdate(tx).Where("id = ?", edit.Id)
		if siteScope != SiteScopeAll {
			query = query.Where("site_id = ?", siteScope)
		}
		if err := query.Take(&current).Error; err != nil {
			return err
		}
		if (current.Status != common.RedemptionCodeStatusEnabled && current.Status != common.RedemptionCodeStatusDisabled) ||
			current.RedeemedTime != 0 || current.UsedUserId != 0 {
			return ErrRedemptionEditUnavailable
		}
		if statusOnly {
			if edit.Status != common.RedemptionCodeStatusEnabled && edit.Status != common.RedemptionCodeStatusDisabled {
				return ErrRedemptionEditUnavailable
			}
			if current.Status == edit.Status {
				return nil
			}
			if edit.Status == common.RedemptionCodeStatusEnabled {
				refunded, err := current.hasProcurementRefund(tx)
				if err != nil {
					return err
				}
				if refunded {
					return ErrRedemptionEditUnavailable
				}
			}
			current.Status = edit.Status
			return tx.Model(&current).Update("status", current.Status).Error
		}
		if (current.SiteId > 0 || current.CostAmount > 0) && edit.Quota != current.Quota {
			return ErrRedemptionEditUnavailable
		}
		current.Name, current.Quota, current.ExpiredTime = edit.Name, edit.Quota, edit.ExpiredTime
		return tx.Model(&current).Select("name", "quota", "expired_time").Updates(&current).Error
	})
	if err != nil {
		return nil, err
	}
	return &current, nil
}

var ErrRedemptionNeedsRefund = errors.New("void the purchased code before deleting it")

// A deletion or expired-code cleanup must preserve unused procurement until
// the tenant has received its refund. The wallet lookup also recognizes codes
// refunded by releases predating this cleanup guard.
func deletableRedemptions(tx *gorm.DB) *gorm.DB {
	relatedID := "'redemption:' || CAST(redemptions.id AS TEXT)"
	if common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		relatedID = "CONCAT('redemption:', redemptions.id)"
	}
	refund := tx.Session(&gorm.Session{NewDB: true}).Model(&SiteWalletLog{}).Select("1").
		Where("site_wallet_logs.related_id = "+relatedID).
		Where("site_wallet_logs.site_id = redemptions.site_id AND site_wallet_logs.type = ?", WalletLogTypeRedemptionVoid)
	return tx.Where("(COALESCE(site_id, 0) = 0 OR COALESCE(cost_amount, 0) = 0 OR status = ? OR COALESCE(used_user_id, 0) <> 0 OR COALESCE(redeemed_time, 0) <> 0 OR EXISTS (?))", common.RedemptionCodeStatusUsed, refund)
}

func (redemption *Redemption) Delete() error {
	return DeleteRedemptionById(redemption.Id)
}

func DeleteRedemptionById(id int) error {
	if id <= 0 {
		return errors.New("id 为空！")
	}
	result := DB.Scopes(deletableRedemptions).Where("id = ?", id).Delete(&Redemption{})
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	var current Redemption
	if err := DB.Select("id").First(&current, id).Error; err != nil {
		return err
	}
	return ErrRedemptionNeedsRefund
}

func DeleteInvalidRedemptions() (int64, error) {
	now := common.GetTimestamp()
	result := DB.Scopes(deletableRedemptions).Where("(status IN ? OR (status = ? AND expired_time != 0 AND expired_time < ?))", []int{common.RedemptionCodeStatusUsed, common.RedemptionCodeStatusDisabled}, common.RedemptionCodeStatusEnabled, now).Delete(&Redemption{})
	return result.RowsAffected, result.Error
}
