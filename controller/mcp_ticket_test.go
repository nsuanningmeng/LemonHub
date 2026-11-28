package controller

import (
	"net/http"
	"net/http/httptest"

	"encoding/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPTicketImageIsRootedAndBounded(t *testing.T) {
	uploads := t.TempDir()
	t.Setenv("UPLOAD_PATH", uploads)
	tickets := filepath.Join(uploads, "tickets")
	require.NoError(t, os.Mkdir(tickets, 0700))
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	data, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(tickets, "receipt.png"), data, 0600))
	img := model.TicketAttachment{FilePath: "tickets/receipt.png", FileSize: int64(len(data)), MimeType: "image/png"}
	got, err := readMCPTicketImage(&img)
	require.NoError(t, err)
	assert.Equal(t, data, got.Data)
	assert.Equal(t, "image/png", got.MIMEType)
	img.MimeType = "image/jpeg"
	_, err = readMCPTicketImage(&img)
	require.Error(t, err)
	img.MimeType, img.FileSize = "image/png", 2<<20
	_, err = readMCPTicketImage(&img)
	require.Error(t, err)
	img.FileSize = int64(len(data))
	require.NoError(t, os.WriteFile(filepath.Join(uploads, "elsewhere.png"), data, 0600))
	for _, name := range []string{"tickets/../elsewhere.png", "elsewhere.png"} {
		img.FilePath = name
		_, err = readMCPTicketImage(&img)
		require.Error(t, err)
	}
	if err := os.Symlink(filepath.Join(uploads, "elsewhere.png"), filepath.Join(tickets, "link.png")); err == nil {
		img.FilePath = "tickets/link.png"
		_, err = readMCPTicketImage(&img)
		require.Error(t, err)
	}
}

func TestMCPTicketNotificationPressureRejectsBeforeAppending(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Ticket{}, &model.TicketMessage{}, &model.TicketAttachment{}))
	ticket := model.Ticket{UserId: 7, Status: model.TicketStatusOpen}
	first := model.TicketMessage{UserId: 7, Content: "support request"}
	require.NoError(t, model.CreateTicketWithMessage(&ticket, &first, nil))
	// Hold all delivery slots to represent notifications still in progress.
	for range cap(mcpTicketNotifications) {
		mcpTicketNotifications <- struct{}{}
		defer func() { <-mcpTicketNotifications }()
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/mcp", nil)
	c.Set("id", 9)
	c.Set("role", common.RoleAdminUser)
	_, err := mcpReplyTicket(c, map[string]any{"ticket_id": ticket.Id, "expected_last_message_id": first.Id, "expected_status": ticket.Status, "content": "received"})
	require.ErrorContains(t, err, "No reply was added")
	var count int64
	require.NoError(t, db.Model(&model.TicketMessage{}).Where("ticket_id = ?", ticket.Id).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
