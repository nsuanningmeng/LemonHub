package model

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrTicketChanged = errors.New("ticket conversation changed")

const MCPTicketContentRunes = 4096

// Fetch one extra character for the truncation marker and exact reply deduplication.
// SQLite text substr stops at an embedded NUL. A byte window also handles old
// SQLite messages containing NUL and always covers at least this many runes.
func mcpTicketMessages(db *gorm.DB) *gorm.DB {
	const fields = "id, ticket_id, user_id, is_admin, created_at, "
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		return db.Select(fields+"SUBSTR(CAST(content AS BLOB), 1, ?) AS content", MCPTicketContentRunes*utf8.UTFMax+1)
	}
	return db.Select(fields+"SUBSTR(content, 1, ?) AS content", MCPTicketContentRunes+1)
}

// A ticket reply and a customer follow-up take the same parent lock as closing
// and retention cleanup. The newest message ID is a cursor even when multiple
// replies arrive in the same second.
func scopedMCPTicket(db *gorm.DB, id, siteScope int) *gorm.DB {
	query := db.Model(&Ticket{}).Where("id = ?", id)
	if siteScope != SiteScopeAll {
		query = query.Where("site_id = ?", siteScope)
	}
	return query
}

// MCPReplyToTicket only appends to the reviewed conversation. An immediate
// repeat of the same committed reply returns its ID without notifying twice.
// After any intervening reply the caller must fetch the conversation again.
func MCPReplyToTicket(ctx context.Context, ticketID, siteScope, expectedID, adminID int, content, expectedStatus string) (*Ticket, int, bool, error) {
	if content == "" || utf8.RuneCountInString(content) > MCPTicketContentRunes {
		return nil, 0, false, errors.New("invalid MCP ticket reply length")
	}
	var ticket Ticket
	var messageID int
	var created bool
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := scopedMCPTicket(lockForUpdate(tx), ticketID, siteScope).First(&ticket).Error; err != nil {
			return err
		}
		var latest []TicketMessage
		if err := mcpTicketMessages(tx).Where("ticket_id = ?", ticketID).Order("id DESC").Limit(2).Find(&latest).Error; err != nil {
			return err
		}
		if len(latest) == 2 && latest[1].Id == expectedID && latest[0].IsAdmin && latest[0].UserId == adminID && latest[0].Content == content {
			messageID = latest[0].Id
			return nil
		}
		if len(latest) == 0 || latest[0].Id != expectedID {
			return ErrTicketChanged
		}
		if ticket.Status == TicketStatusClosed {
			return ErrTicketClosed
		}
		if ticket.Status != expectedStatus {
			return ErrTicketChanged
		}
		msg := TicketMessage{UserId: adminID, IsAdmin: true, Content: content}
		if err := appendTicketReply(tx, &ticket, &msg, nil); err != nil {
			return err
		}
		messageID, created = msg.Id, true
		return nil
	})
	if err != nil {
		return nil, 0, false, err
	}
	return &ticket, messageID, created, nil
}

func MCPCloseTicket(ctx context.Context, ticketID, siteScope, expectedID int, expectedStatus string) error {
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var ticket Ticket
		if err := scopedMCPTicket(lockForUpdate(tx), ticketID, siteScope).First(&ticket).Error; err != nil {
			return err
		}
		var last TicketMessage
		if err := tx.Select("id").Where("ticket_id = ?", ticketID).Order("id DESC").Take(&last).Error; err != nil {
			return err
		}
		if last.Id != expectedID {
			return ErrTicketChanged
		}
		if ticket.Status == TicketStatusClosed {
			return nil
		}
		if ticket.Status != expectedStatus {
			return ErrTicketChanged
		}
		now := common.GetTimestamp()
		return tx.Model(&ticket).Updates(map[string]any{
			"status": TicketStatusClosed, "updated_at": now, "closed_at": now,
		}).Error
	})
}

type MCPTicketDetail struct {
	Ticket               *Ticket
	Messages             []TicketMessage
	Attachments          []TicketAttachment
	HasMore              bool
	AttachmentsTruncated bool
}

func GetMCPTicketDetail(ctx context.Context, id, siteScope, beforeID int) (*MCPTicketDetail, error) {
	db := DB.WithContext(ctx)
	var ticket Ticket
	if err := scopedMCPTicket(db, id, siteScope).First(&ticket).Error; err != nil {
		return nil, err
	}
	res := &MCPTicketDetail{Ticket: &ticket}
	q := mcpTicketMessages(db).Where("ticket_id = ?", id)
	if beforeID > 0 {
		q = q.Where("id < ?", beforeID)
	}
	const limit = 5
	if err := q.Order("id DESC").Limit(limit + 1).Find(&res.Messages).Error; err != nil {
		return nil, err
	}
	if len(res.Messages) > limit {
		res.HasMore, res.Messages = true, res.Messages[:limit]
	}
	ids := make([]int, 0, len(res.Messages))
	for _, message := range res.Messages {
		ids = append(ids, message.Id)
	}
	if len(ids) > 0 {
		err := db.Select("id", "file_name", "message_id", "file_size", "mime_type").
			Where("ticket_id = ? AND site_id = ? AND message_id IN ?", ticket.Id, ticket.SiteId, ids).
			Order("id").Limit(101).Find(&res.Attachments).Error
		if err != nil {
			return nil, err
		}
		if len(res.Attachments) > 100 {
			res.AttachmentsTruncated, res.Attachments = true, res.Attachments[:100]
		}
	}
	return res, nil
}

// An ID from a staged upload or an attachment bound to another ticket never
// authorizes a download, even if the caller can manage tickets at both sites.
func GetMCPTicketAttachment(ctx context.Context, ticketID, attachmentID, siteScope int) (*TicketAttachment, error) {
	db := DB.WithContext(ctx)
	var ticket Ticket
	if err := scopedMCPTicket(db, ticketID, siteScope).First(&ticket).Error; err != nil {
		return nil, err
	}
	var attachment TicketAttachment
	messages := db.Model(&TicketMessage{}).Select("id").Where("ticket_id = ?", ticket.Id)
	err := db.Where("id = ? AND ticket_id = ? AND site_id = ? AND message_id IN (?)",
		attachmentID, ticket.Id, ticket.SiteId, messages).First(&attachment).Error
	return &attachment, err
}
