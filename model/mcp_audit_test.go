package model

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMCPAuditRecordsCommittedWorkAfterDisconnectWithBoundedDatabaseIO(t *testing.T) {
	setupRewardTestDB(t)
	recipient := User{Username: "recipient", AffCode: "audit-user"}
	require.NoError(t, DB.Create(&recipient).Error)
	// Check the deadline on the actual operations, including acquisition of
	// a main database connection for the separate user-visible history.
	checkBudget := func(tx *gorm.DB) {
		_, bounded := tx.Statement.Context.Deadline()
		assert.True(t, bounded)
		assert.NoError(t, tx.Statement.Context.Err())
	}
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("audit_budget", checkBudget))
	require.NoError(t, LOG_DB.Callback().Create().Before("gorm:create").Register("audit_budget", checkBudget))

	disconnected, cancel := context.WithCancel(t.Context())
	cancel()
	const operatorID = 400
	adminInfo := map[string]any{"credential_id": 17}
	RecordMCPOperationAuditLog(disconnected, operatorID, "authenticated-operator", "MCP ticket_close", "127.0.0.1", "mcp.tool",
		map[string]any{"ticket_id": 5}, adminInfo, map[string]any{"success": true})
	RecordMCPUserManagementLog(disconnected, recipient.Id, "subscription reset", adminInfo)

	var records []Log
	require.NoError(t, LOG_DB.Order("id").Find(&records).Error)
	require.Len(t, records, 2)
	assert.Equal(t, "authenticated-operator", records[0].Username)
	assert.Equal(t, operatorID, records[0].UserId)
	assert.NotEmpty(t, records[0].RequestId)
	assert.JSONEq(t, `{"op":{"action":"mcp.tool","params":{"ticket_id":5}},"admin_info":{"credential_id":17},"audit_info":{"success":true}}`, records[0].Other)
	assert.Equal(t, recipient.Id, records[1].UserId)
	assert.Equal(t, recipient.Username, records[1].Username)
	assert.Equal(t, "subscription reset", records[1].Content)
	assert.JSONEq(t, `{"admin_info":{"credential_id":17}}`, records[1].Other)
}
