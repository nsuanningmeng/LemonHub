package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPTicketWriteSerializesWithCustomerRepliesAndRetries(t *testing.T) {
	db := ticketSafetyDB(t)
	ticket := Ticket{UserId: 7, SiteId: 2, Status: TicketStatusOpen}
	first := TicketMessage{UserId: 7, Content: "Please check my reward"}
	require.NoError(t, CreateTicketWithMessage(&ticket, &first, nil))
	ctx := t.Context()
	_, _, _, err := MCPReplyToTicket(ctx, ticket.Id, 1, first.Id, 9, "Receipt verified", TicketStatusOpen)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	updated, replyID, created, err := MCPReplyToTicket(ctx, ticket.Id, 2, first.Id, 9, "Receipt verified", TicketStatusOpen)
	require.NoError(t, err)
	assert.True(t, created)
	assert.Equal(t, TicketStatusAwaitingUser, updated.Status)
	_, repeatedID, created, err := MCPReplyToTicket(ctx, ticket.Id, 2, first.Id, 9, "Receipt verified", TicketStatusOpen)
	require.NoError(t, err)
	assert.False(t, created)
	assert.Equal(t, replyID, repeatedID)

	followup := TicketMessage{UserId: 7, Content: "One more question"}
	require.NoError(t, ReplyToTicket(&ticket, &followup, nil))
	require.ErrorIs(t, MCPCloseTicket(ctx, ticket.Id, 2, replyID, TicketStatusAwaitingUser), ErrTicketChanged)
	_, _, _, err = MCPReplyToTicket(ctx, ticket.Id, 2, first.Id, 9, "Receipt verified", TicketStatusOpen)
	require.ErrorIs(t, err, ErrTicketChanged)
	var count int64
	require.NoError(t, db.Model(&TicketMessage{}).Where("ticket_id = ?", ticket.Id).Count(&count).Error)
	assert.EqualValues(t, 3, count)
	require.NoError(t, db.First(&ticket, ticket.Id).Error)
	assert.Equal(t, TicketStatusOpen, ticket.Status)
	require.ErrorIs(t, MCPCloseTicket(ctx, ticket.Id, 1, followup.Id, TicketStatusOpen), gorm.ErrRecordNotFound)
	require.NoError(t, MCPCloseTicket(ctx, ticket.Id, SiteScopeAll, followup.Id, TicketStatusOpen))
	require.NoError(t, MCPCloseTicket(ctx, ticket.Id, SiteScopeAll, followup.Id, TicketStatusOpen))
	_, _, _, err = MCPReplyToTicket(ctx, ticket.Id, 2, followup.Id, 9, "Reopening a closed ticket", TicketStatusOpen)
	require.ErrorIs(t, err, ErrTicketClosed)
	require.NoError(t, db.First(&ticket, ticket.Id).Error)
	assert.Equal(t, TicketStatusClosed, ticket.Status)
}

func TestMCPTicketEvidenceBoundToTicketAndSite(t *testing.T) {
	db := ticketSafetyDB(t)
	first := Ticket{UserId: 2, SiteId: 1, Status: TicketStatusOpen}
	other := Ticket{UserId: 7, SiteId: 2, Status: TicketStatusOpen}
	firstMessage := TicketMessage{UserId: 2, Content: "first"}
	otherMessage := TicketMessage{UserId: 7, Content: "second"}
	require.NoError(t, CreateTicketWithMessage(&first, &firstMessage, nil))
	require.NoError(t, CreateTicketWithMessage(&other, &otherMessage, nil))
	visible := TicketAttachment{SiteId: 1, TicketId: first.Id, MessageId: firstMessage.Id, FileName: "receipt.png"}
	staged := TicketAttachment{SiteId: 1}
	misbound := TicketAttachment{SiteId: 1, TicketId: first.Id, MessageId: otherMessage.Id}
	crossSite := TicketAttachment{SiteId: 2, TicketId: first.Id, MessageId: firstMessage.Id}
	for _, a := range []*TicketAttachment{&visible, &staged, &misbound, &crossSite} {
		require.NoError(t, db.Create(a).Error)
	}
	ctx := t.Context()
	detail, err := GetMCPTicketDetail(ctx, first.Id, 1, 0)
	require.NoError(t, err)
	require.Len(t, detail.Messages, 1)
	assert.Equal(t, firstMessage.Id, detail.Messages[0].Id)
	require.Len(t, detail.Attachments, 1)
	assert.Equal(t, visible.Id, detail.Attachments[0].Id)
	_, err = GetMCPTicketDetail(ctx, first.Id, 2, 0)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = GetMCPTicketAttachment(ctx, first.Id, visible.Id, 1)
	require.NoError(t, err)
	_, err = GetMCPTicketAttachment(ctx, first.Id, visible.Id, 2)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	for _, id := range []int{staged.Id, misbound.Id, crossSite.Id} {
		_, err = GetMCPTicketAttachment(ctx, first.Id, id, SiteScopeAll)
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	}
}

func TestMCPTicketStatusEditsWithoutNewMessagesRejectStaleWrites(t *testing.T) {
	db := ticketSafetyDB(t)
	ticket := Ticket{UserId: 7, SiteId: 2, Status: TicketStatusOpen}
	first := TicketMessage{UserId: 7, Content: "request"}
	require.NoError(t, CreateTicketWithMessage(&ticket, &first, nil))
	require.NoError(t, db.Model(&ticket).Update("status", TicketStatusAwaitingUser).Error)
	_, _, _, err := MCPReplyToTicket(t.Context(), ticket.Id, 2, first.Id, 9, "followup", TicketStatusOpen)
	require.ErrorIs(t, err, ErrTicketChanged)
	require.ErrorIs(t, MCPCloseTicket(t.Context(), ticket.Id, 2, first.Id, TicketStatusOpen), ErrTicketChanged)
	var n int64
	require.NoError(t, db.Model(&TicketMessage{}).Where("ticket_id = ?", ticket.Id).Count(&n).Error)
	assert.EqualValues(t, 1, n)
	require.NoError(t, db.First(&ticket, ticket.Id).Error)
	assert.Equal(t, TicketStatusAwaitingUser, ticket.Status)
}

func TestMCPTicketDetailKeepsUnicodeEvidenceAndBoundsLegacyText(t *testing.T) {
	db := ticketSafetyDB(t)
	ticket := Ticket{UserId: 7, SiteId: 2, Status: TicketStatusOpen}
	// NUL-bearing text is possible in SQLite TEXT. Keep the preview exact even
	// though SQLite's substring on TEXT would stop before the first NUL.
	content := "a\x00" + strings.Repeat("票", 25000)
	first := TicketMessage{UserId: 7, Content: content}
	require.NoError(t, CreateTicketWithMessage(&ticket, &first, nil))
	detail, err := GetMCPTicketDetail(t.Context(), ticket.Id, 2, 0)
	require.NoError(t, err)
	require.Len(t, detail.Messages, 1)
	preview := []rune(detail.Messages[0].Content)
	require.Greater(t, len(preview), MCPTicketContentRunes)
	assert.Equal(t, []rune(content)[:MCPTicketContentRunes], preview[:MCPTicketContentRunes])
	assert.Less(t, len(detail.Messages[0].Content), len(content))
	var stored TicketMessage
	require.NoError(t, db.First(&stored, first.Id).Error)
	assert.Equal(t, content, stored.Content)
}
