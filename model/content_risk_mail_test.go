package model

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Listen only on loopback and use reserved example.invalid recipients. Capture
// the SMTP envelope and message as accepted by the transactional mail path.
func riskMailSink(t *testing.T, reject bool) <-chan string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	oldOptions := common.OptionMap
	server, port, from := common.SMTPServer, common.SMTPPort, common.SMTPFrom
	account, token, ssl, tls := common.SMTPAccount, common.SMTPToken, common.SMTPSSLEnabled, common.SMTPStartTLSEnabled
	common.OptionMap = map[string]string{"EmailProvider": "smtp"}
	common.SMTPServer, common.SMTPPort, common.SMTPFrom = "127.0.0.1", listener.Addr().(*net.TCPAddr).Port, "local@example.invalid"
	common.SMTPAccount, common.SMTPToken, common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = "", "", false, false
	messages := make(chan string, 8)
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			_, _ = fmt.Fprint(conn, "220 local\r\n")
			reader := bufio.NewScanner(conn)
			data := false
			var body strings.Builder
			for reader.Scan() {
				line := reader.Text()
				if data && line != "." {
					body.WriteString(line)
					body.WriteByte('\n')
					continue
				}
				switch {
				case line == "QUIT":
					_, _ = fmt.Fprint(conn, "221 goodbye\r\n")
				case line == "DATA":
					data = true
					_, _ = fmt.Fprint(conn, "354 continue\r\n")
				case line == ".":
					messages <- body.String()
					data = false
					_, _ = fmt.Fprint(conn, "250 ok\r\n")
				case reject && strings.HasPrefix(line, "RCPT TO"):
					_, _ = fmt.Fprint(conn, "451 retry later\r\n")
				default:
					_, _ = fmt.Fprint(conn, "250 local\r\n")
				}
			}
			_ = conn.Close()
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		wg.Wait()
		close(messages)
		common.SMTPServer, common.SMTPPort, common.SMTPFrom = server, port, from
		common.SMTPAccount, common.SMTPToken, common.SMTPSSLEnabled, common.SMTPStartTLSEnabled = account, token, ssl, tls
		common.OptionMap = oldOptions
	})
	return messages
}

func TestContentRiskFiveConfirmedOnlyDisableAndNotifyOnce(t *testing.T) {
	cfg, e := riskEventFixture(t)
	messages := riskMailSink(t, false)
	ctx := t.Context()
	session := UserSession{
		SID: "synthetic-browser", UserID: e.UserID, Version: 1, UserAuthVersion: 1,
		Status: UserSessionStatusActive, RefreshHash: "synthetic-hash", LoginMethod: "password",
		LastActiveAt: time.Now().Unix(), ExpiresAt: time.Now().Add(time.Hour).Unix(),
	}
	require.NoError(t, DB.Create(&session).Error)
	raw := []byte("private synthetic body")
	var disabledID int
	for n := 1; n <= 5; n++ {
		e.RequestID = fmt.Sprintf("sample-%d", n)
		if n == 5 {
			e.Details.Hits = []string{"explicit", "roleplay"}
			e.Details.Penalties = []string{"explicit", "roleplay"}
		}
		require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
		require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
		a, err := RiskAccountStatus(0, e.UserID, cfg)
		require.NoError(t, err)
		assert.Equal(t, n, a.Count)
		if n < 3 {
			assert.Equal(t, "watch", a.Level)
		} else {
			assert.Equal(t, "high", a.Level)
		}
		if n < 5 {
			assert.Zero(t, a.DisabledEventID)
		} else {
			assert.Positive(t, a.DisabledEventID)
			disabledID = a.DisabledEventID
			assert.Equal(t, map[string]int{"explicit": 5, "roleplay": 1}, a.CountsByDirection)
		}
	}
	require.NoError(t, DB.Where("sid = ?", session.SID).Take(&session).Error)
	assert.Equal(t, UserSessionStatusRevoked, session.Status)
	require.NoError(t, RunRiskJobs(ctx, 0, cfg))
	require.NoError(t, RunRiskJobs(ctx, 0, cfg))
	require.Len(t, messages, 2)
	contents := <-messages + <-messages
	assert.Contains(t, contents, "To: account@example.invalid")
	assert.Contains(t, contents, "To: risk@example.invalid")
	assert.NotContains(t, contents, string(raw))
	assert.Contains(t, contents, "累计 5 次")
	detail, err := RiskEventDetail(0, disabledID)
	require.NoError(t, err)
	assert.Equal(t, "sent", detail["event"].(RiskEvent).MailStatus)
	require.NoError(t, ActOnRiskEvent(0, disabledID, 77, common.RoleAdminUser, "false_positive", "corrected", cfg))
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 4, account.Count)
	assert.True(t, account.ReviewUnban)
	assert.Equal(t, disabledID, account.DisabledEventID)
	require.NoError(t, ActOnRiskEvent(0, disabledID, 77, common.RoleAdminUser, "unban", "verified", cfg))
	require.NoError(t, RecordRiskEvent(ctx, &e, raw, cfg))
	require.NoError(t, RunRiskJobs(ctx, 0, cfg))
	assert.Empty(t, messages)
	var user User
	require.NoError(t, DB.First(&user, e.UserID).Error)
	assert.Equal(t, common.UserStatusEnabled, user.Status)
	assert.EqualValues(t, 3, user.AuthVersion)
	account, err = RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	assert.Equal(t, 4, account.Count)
	assert.Equal(t, "high", account.Level)
	assert.Zero(t, account.DisabledEventID)
}

func TestContentRiskTemporarySMTPFailureDoesNotUndoDisable(t *testing.T) {
	cfg, e := riskEventFixture(t)
	cfg.DisableAt = 1
	messages := riskMailSink(t, true)
	ctx := t.Context()
	require.NoError(t, RecordRiskEvent(ctx, &e, []byte("synthetic"), cfg))
	require.NoError(t, RunRiskJobs(ctx, 0, cfg))
	var user User
	require.NoError(t, DB.First(&user, e.UserID).Error)
	assert.Equal(t, common.UserStatusDisabled, user.Status)
	var jobs []riskMail
	require.NoError(t, DB.Find(&jobs).Error)
	require.Len(t, jobs, 2)
	assert.Empty(t, messages)
	for _, j := range jobs {
		assert.Equal(t, "retry", j.Status)
		assert.Equal(t, 1, j.Attempts)
		assert.Greater(t, j.NextAttempt, j.CreatedAt)
	}
}

func TestContentRiskWarningAndUnbanTemplatesEscapeHTML(t *testing.T) {
	cfg, e := riskEventFixture(t)
	messages := riskMailSink(t, false)
	cfg.NotifyUser = false
	cfg.WarnAt = 1
	cfg.WarningMessage = "<script>alert('test')</script> category {category}, count {count}"
	cfg.UnbanMessage = "cleared {event_id}"
	e.Rules.Directions[0].DisableAt = 2
	for _, name := range []string{"warning", "disabled"} {
		e.RequestID = name
		require.NoError(t, RecordRiskEvent(t.Context(), &e, []byte("private text"), cfg))
	}
	account, err := RiskAccountStatus(0, e.UserID, cfg)
	require.NoError(t, err)
	require.Positive(t, account.DisabledEventID)
	require.NoError(t, ActOnRiskEvent(0, account.DisabledEventID, 77, common.RoleAdminUser, "unban", "reviewed", cfg))
	require.NoError(t, RunRiskJobs(t.Context(), 0, cfg))
	require.Len(t, messages, 3)
	warning := <-messages
	assert.NotContains(t, warning, "<script>")
	assert.Contains(t, warning, "&lt;script&gt;")
	assert.Contains(t, warning, "category explicit, count 1")
	assert.NotContains(t, warning, "private text")
	assert.Contains(t, <-messages, "已因内容风控禁用")
	assert.Contains(t, <-messages, fmt.Sprintf("cleared %d", account.DisabledEventID))
}
