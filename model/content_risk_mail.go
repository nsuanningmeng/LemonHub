package model

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"gorm.io/gorm"
)

type riskMail struct {
	ID          int    `json:"id" gorm:"primaryKey"`
	SiteID      int    `json:"site_id" gorm:"index:idx_risk_mail_due,priority:1"`
	EventID     int    `json:"event_id" gorm:"uniqueIndex:idx_risk_mail_event_recipient"`
	Kind        string `json:"kind" gorm:"size:16;uniqueIndex:idx_risk_mail_event_recipient"`
	Recipient   string `json:"recipient" gorm:"size:16;uniqueIndex:idx_risk_mail_event_recipient"`
	Address     string `json:"-"`
	Body        string `json:"-"`
	CreatedAt   int64  `json:"created_at"`
	Status      string `json:"status" gorm:"size:24;index:idx_risk_mail_due,priority:2"`
	Attempts    int    `json:"attempts"`
	NextAttempt int64  `json:"next_attempt" gorm:"index:idx_risk_mail_due,priority:3"`
}

func enqueueRiskMail(tx *gorm.DB, u *User, e *RiskEvent, cfg riskcfg.Config, kind string, count int) error {
	common.OptionMapRWMutex.RLock()
	provider := common.OptionMap["EmailProvider"]
	configured := (provider == "" || provider == "smtp") && common.SMTPServer != ""
	if provider == "resend" {
		configured = common.ValidateResendConfiguration(common.OptionMap["ResendApiKey"], common.OptionMap["ResendFrom"]) == nil
	}
	common.OptionMapRWMutex.RUnlock()
	when := time.Now().UTC().Format(time.RFC3339)
	action, template := "账户已因内容风控禁用。", cfg.DisabledMessage
	switch kind {
	case "warning":
		action, template = "账户内容风控提醒。", cfg.WarningMessage
	case "unban":
		action, template = "本次内容风控禁用已解除。", cfg.UnbanMessage
	}
	// The allow-listed fields are server metadata. The raw message, request
	// headers, tool output and model explanations never enter this template.
	variables := strings.NewReplacer("{site_id}", strconv.Itoa(e.SiteID), "{event_id}", strconv.Itoa(e.ID), "{category}", e.Direction, "{count}", strconv.Itoa(count), "{time}", when, "{appeal_url}", cfg.AppealURL)
	message := html.EscapeString(variables.Replace(strings.TrimSpace(template)))
	body := fmt.Sprintf("%s<br>站点 %d · 事件 %d · 时间 %s<br>分类 %s · 窗口累计 %d 次<br>申诉 %s", action, e.SiteID, e.ID, when, html.EscapeString(e.Direction), count, html.EscapeString(cfg.AppealURL))
	if message != "" {
		body += "<br>" + strings.ReplaceAll(message, "\n", "<br>")
	}
	targets := []riskMail{{Recipient: "admin", Address: strings.TrimSpace(cfg.AdminEmail)}}
	if cfg.NotifyUser && (u.Email == "" || !strings.EqualFold(strings.TrimSpace(u.Email), targets[0].Address)) {
		targets = append(targets, riskMail{Recipient: "user", Address: strings.TrimSpace(u.Email)})
	}
	for _, j := range targets {
		j.SiteID, j.EventID, j.Body, j.Kind = e.SiteID, e.ID, body, kind
		address, err := mail.ParseAddress(j.Address)
		switch {
		case j.Address == "" && j.Recipient == "user":
			j.Status = "no_email"
		case !configured || j.Address == "":
			j.Status = "not_configured"
		case err != nil || address.Address != j.Address || strings.ContainsAny(j.Address, ";\r\n"):
			j.Status = "failed"
		default:
			j.Status = "queued"
		}
		if err := tx.Create(&j).Error; err != nil {
			return err
		}
		e.MailStatus = riskMailSummary(e.MailStatus, j.Status)
	}
	return nil
}

// Keep failure and uncertainty visible even when another recipient succeeds.
func riskMailSummary(statuses ...string) string {
	priorities := map[string]int{"sent": 1, "not_configured": 2, "no_email": 3, "queued": 4, "sending": 4, "retry": 5, "failed": 6, "unknown": 7}
	summary := "none"
	for _, status := range statuses {
		if priorities[status] > priorities[summary] {
			summary = status
		}
	}
	return summary
}

// A timeout after DATA or an interrupted HTTP response can follow a successful
// delivery. Only retry if the connection failed or a provider rejected it.
func riskMailOutcome(err error, attempts int) string {
	if err == nil {
		return "sent"
	}
	var op *net.OpError
	var reply *textproto.Error
	var rejection *common.RcptRejectionError
	var status int
	switch {
	case errors.As(err, &reply):
		if reply.Code >= 500 {
			return "failed"
		}
	case errors.As(err, &rejection):
		if rejection.Code >= 500 {
			return "failed"
		}
	case errors.As(err, &op) && op.Op == "dial":
	case strings.HasPrefix(err.Error(), "Resend email delivery failed (HTTP "):
		_, parseErr := fmt.Sscanf(err.Error(), "Resend email delivery failed (HTTP %d)", &status)
		if parseErr != nil {
			return "unknown"
		}
		if status < 500 && status != 429 {
			return "failed"
		}
	default:
		return "unknown"
	}
	if attempts >= 4 {
		return "failed"
	}
	return "retry"
}

func finishRiskMail(db *gorm.DB, job riskMail, status string, next int64) error {
	return riskTransaction(db, job.SiteID, func(tx *gorm.DB) error {
		var event RiskEvent
		if err := lockForUpdate(tx).Select("id").Where("site_id = ? AND id = ?", job.SiteID, job.EventID).Take(&event).Error; err != nil {
			return err
		}
		result := tx.Model(&riskMail{}).Where("site_id = ? AND event_id = ? AND id = ? AND status = ? AND attempts = ?", job.SiteID, job.EventID, job.ID, "sending", job.Attempts).
			Updates(map[string]any{"status": status, "next_attempt": next})
		if result.Error != nil || result.RowsAffected != 1 {
			return result.Error
		}
		var statuses []string
		if err := tx.Model(&riskMail{}).Where("site_id = ? AND event_id = ?", job.SiteID, job.EventID).Pluck("status", &statuses).Error; err != nil {
			return err
		}
		return tx.Model(&event).Update("mail_status", riskMailSummary(statuses...)).Error
	})
}

var riskMailSlots = make(chan struct{}, 2)

// Claim with a conditional update. An interrupted delivery after handing off
// to SMTP has unknown success and must not be resent automatically.
func deliverRiskMail(ctx context.Context, j riskMail) error {
	if (j.Status != "queued" && j.Status != "retry") || j.Attempts < 0 || j.Attempts >= 4 {
		return nil
	}
	select {
	case riskMailSlots <- struct{}{}:
	default:
		return nil
	}
	now := time.Now().Unix()
	db := DB.WithContext(ctx)
	result := db.Model(&riskMail{}).Where("site_id = ? AND event_id = ? AND id = ? AND status = ? AND attempts = ? AND next_attempt <= ?", j.SiteID, j.EventID, j.ID, j.Status, j.Attempts, now).
		Updates(map[string]any{"status": "sending", "attempts": j.Attempts + 1, "next_attempt": now + 300})
	if result.Error != nil || result.RowsAffected != 1 {
		<-riskMailSlots
		return result.Error
	}
	done := make(chan error, 1)
	go func() {
		defer func() {
			<-riskMailSlots
			if recover() != nil {
				done <- errors.New("risk mail delivery interrupted")
			}
		}()
		err := common.SendEmail("LemonHub · 内容风控通知", j.Address, j.Body)
		j.Attempts++
		status := riskMailOutcome(err, j.Attempts)
		var next int64
		if status == "retry" {
			next = time.Now().Unix() + (30 << (j.Attempts - 1))
		}
		finish, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		done <- finishRiskMail(DB.WithContext(finish), j, status, next)
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-done:
		return err
	}
}

func RunRiskJobs(ctx context.Context, siteID int, cfg riskcfg.Config) error {
	db := DB.WithContext(ctx)
	var failures []error
	var accounts []RiskAccount
	if err := db.Where("site_id = ? AND auth_pending > 0", siteID).Limit(16).Find(&accounts).Error; err != nil {
		return err
	}
	for _, a := range accounts {
		if err := finishRiskAuth(a); err != nil {
			failures = append(failures, err)
		}
	}
	var pending []int
	if err := db.Model(&RiskEvent{}).Where("site_id = ? AND auto_pending = ?", siteID, true).Order("id ASC").Limit(32).Pluck("id", &pending).Error; err != nil {
		return err
	}
	for _, id := range pending {
		if err := actOnRiskEvent(ctx, siteID, id, 0, 0, "auto_confirm", "", cfg); err != nil {
			failures = append(failures, err)
		}
	}
	now := time.Now().Unix()
	if cfg.CleanupMinutes > 0 {
		var storage RiskStorage
		if err := db.Where("site_id = ?", siteID).Limit(1).Find(&storage).Error; err != nil {
			return err
		}
		if storage.UsedBytes > 0 && storage.LastCleanup+int64(cfg.CleanupMinutes)*60 <= now {
			if _, err := CleanRiskEvidence(ctx, siteID, 0, cfg); err != nil {
				failures = append(failures, err)
			}
		}
	}
	var interrupted []riskMail
	if err := db.Where("site_id = ? AND status = ? AND next_attempt <= ?", siteID, "sending", now).Order("id ASC").Limit(16).Find(&interrupted).Error; err != nil {
		return err
	}
	for _, job := range interrupted {
		if err := finishRiskMail(db, job, "unknown", 0); err != nil {
			failures = append(failures, err)
		}
	}
	var ready []riskMail
	if err := db.Where("site_id = ? AND status IN ? AND next_attempt <= ?", siteID, []string{"queued", "retry"}, now).Order("id ASC").Limit(16).Find(&ready).Error; err != nil {
		return err
	}
	for _, j := range ready {
		if err := deliverRiskMail(ctx, j); err != nil {
			failures = append(failures, err)
		}
	}
	if err := expireRiskTelemetry(ctx, siteID); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}
