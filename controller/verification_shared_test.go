package controller

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSharedVerification(t *testing.T) (*gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ExternalIdentityClaim{}, &model.EmailSuppression{}, &model.Token{}))
	require.NoError(t, i18n.Init())
	server := miniredis.RunT(t)
	previousClient := common.RDB
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	common.RedisEnabled = true
	previousLogin := common.PasswordLoginEnabled
	common.PasswordLoginEnabled = true
	previousRegister, previousPassword, previousVerify := common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled
	previousGift, previousToken := common.QuotaForNewUser, constant.GenerateDefaultToken
	common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = true, true, true
	common.QuotaForNewUser, constant.GenerateDefaultToken = 0, false
	t.Cleanup(func() {
		common.PasswordLoginEnabled = previousLogin
		common.RDB.Close()
		common.RDB = previousClient
		common.RegisterEnabled, common.PasswordRegisterEnabled, common.EmailVerificationEnabled = previousRegister, previousPassword, previousVerify
		common.QuotaForNewUser, constant.GenerateDefaultToken = previousGift, previousToken
	})
	return db, server
}

func verificationRequest(handler gin.HandlerFunc, siteID, userID int, target, body string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeySiteId, siteID)
	c.Set("id", userID)
	handler(c)
	return recorder
}

func verificationResponse(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &body), response.Body.String())
	return body
}

type verificationSMTP struct {
	listener net.Listener
	messages chan string
	gate     chan struct{}
	accepts  atomic.Int64
	wg       sync.WaitGroup
}

// All delivery in these tests terminates at this local SMTP server. When gated,
// the first DATA response fails only after the next send has completed.
func startVerificationSMTP(t *testing.T, gated bool) *verificationSMTP {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &verificationSMTP{listener: listener, messages: make(chan string, 4)}
	if gated {
		server.gate = make(chan struct{})
	}
	previous := common.SMTPConfig{
		Server: common.SMTPServer, Port: common.SMTPPort, From: common.SMTPFrom,
		Account: common.SMTPAccount, Token: common.SMTPToken,
		SSLEnabled: common.SMTPSSLEnabled, StartTLSEnabled: common.SMTPStartTLSEnabled,
		ForceAuthLogin: common.SMTPForceAuthLogin,
	}
	host, port, err := net.SplitHostPort(listener.Addr().String())
	require.NoError(t, err)
	portNumber, err := strconv.Atoi(port)
	require.NoError(t, err)
	common.SMTPServer, common.SMTPPort = host, portNumber
	common.SMTPFrom, common.SMTPAccount, common.SMTPToken = "sender@example.test", "", ""
	common.SMTPSSLEnabled, common.SMTPStartTLSEnabled, common.SMTPForceAuthLogin = false, false, false
	server.wg.Add(1)
	go func() {
		defer server.wg.Done()
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			sequence := server.accepts.Add(1)
			server.wg.Add(1)
			go func() {
				defer server.wg.Done()
				defer connection.Close()
				reader := textproto.NewReader(bufio.NewReader(connection))
				fmt.Fprint(connection, "220 localhost ESMTP\r\n")
				for {
					line, err := reader.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"), strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
						fmt.Fprint(connection, "250 localhost\r\n")
					case line == "DATA":
						fmt.Fprint(connection, "354 continue\r\n")
						message, err := reader.ReadDotBytes()
						if err != nil {
							return
						}
						server.messages <- string(message)
						if sequence == 1 && server.gate != nil {
							<-server.gate
							fmt.Fprint(connection, "451 delivery rejected\r\n")
						} else {
							fmt.Fprint(connection, "250 accepted\r\n")
						}
					case line == "QUIT":
						fmt.Fprint(connection, "221 bye\r\n")
						return
					default:
						fmt.Fprint(connection, "500 unsupported\r\n")
					}
				}
			}()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		if server.gate != nil {
			select {
			case <-server.gate:
			default:
				close(server.gate)
			}
		}
		server.wg.Wait()
		common.SMTPServer, common.SMTPPort, common.SMTPFrom = previous.Server, previous.Port, previous.From
		common.SMTPAccount, common.SMTPToken = previous.Account, previous.Token
		common.SMTPSSLEnabled, common.SMTPStartTLSEnabled, common.SMTPForceAuthLogin = previous.SSLEnabled, previous.StartTLSEnabled, previous.ForceAuthLogin
	})
	return server
}

func TestSharedVerificationRegistrationAndEmailBinding(t *testing.T) {
	db, server := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	previousRestricted, previousDomains := common.EmailDomainRestrictionEnabled, common.EmailDomainWhitelist
	common.EmailDomainRestrictionEnabled, common.EmailDomainWhitelist = true, []string{"EXAMPLE.TEST"}
	t.Cleanup(func() {
		common.EmailDomainRestrictionEnabled, common.EmailDomainWhitelist = previousRestricted, previousDomains
	})
	response := verificationRequest(SendEmailVerification, 7, 0, "/verify?email=New%40Example.TEST", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, true, verificationResponse(t, response)["success"])
	message := <-smtp.messages
	match := regexp.MustCompile(`<strong>([^<]+)</strong>`).FindStringSubmatch(message)
	require.Len(t, match, 2)
	code := match[1]
	// A separate client represents the node handling the registration request.
	firstClient := common.RDB
	common.RDB = redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { firstClient.Close() })
	body := fmt.Sprintf(`{"username":"registered","password":"password-123","email":"new@example.test","verification_code":%q}`, code)
	response = verificationRequest(Register, 8, 0, "/register", body)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	response = verificationRequest(Register, 7, 0, "/register", body)
	require.Equal(t, true, verificationResponse(t, response)["success"], response.Body.String())
	var registered model.User
	require.NoError(t, db.Where("username = ? AND site_id = ?", "registered", 7).First(&registered).Error)
	assert.Equal(t, "new@example.test", registered.Email)
	response = verificationRequest(Register, 7, 0, "/register", strings.Replace(body, "registered", "replay", 1))
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	var replayCount int64
	require.NoError(t, db.Model(&model.User{}).Where("username = ?", "replay").Count(&replayCount).Error)
	assert.Zero(t, replayCount)

	bindUser := model.User{Username: "bind-user", Password: "hashed", SiteId: 7, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&bindUser).Error)
	require.NoError(t, common.RegisterVerificationCodeWithKey(emailVerificationKey("bound@example.test", 7), "bind", common.EmailVerificationPurpose))
	bindBody := `{"email":"BOUND@example.test","code":"bind"}`
	response = verificationRequest(EmailBind, 8, bindUser.Id, "/email/bind", bindBody)
	assert.Equal(t, http.StatusForbidden, response.Code)
	response = verificationRequest(EmailBind, 7, bindUser.Id, "/email/bind", bindBody)
	require.Equal(t, true, verificationResponse(t, response)["success"], response.Body.String())
	require.NoError(t, db.First(&bindUser, bindUser.Id).Error)
	assert.Equal(t, "bound@example.test", bindUser.Email)
	response = verificationRequest(EmailBind, 7, bindUser.Id, "/email/bind", bindBody)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
}

func TestSharedVerificationResetIsSiteScopedAndConsumedBeforeBusinessFailure(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	for _, siteID := range []int{7, 8} {
		require.NoError(t, db.Create(&model.User{Username: "reset-user", Password: "old-hash", Email: "reset@example.test", SiteId: siteID, AffCode: fmt.Sprintf("reset-%d", siteID), Status: common.UserStatusEnabled}).Error)
	}
	key := passwordResetVerificationKey("reset@example.test", 7)
	response := verificationRequest(SendPasswordResetEmail, 7, 0, "/reset/send?email=Reset%40Example.TEST", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, true, verificationResponse(t, response)["success"])
	message := <-smtp.messages
	link := regexp.MustCompile(`href='([^']+)'`).FindStringSubmatch(message)
	require.Len(t, link, 2)
	parsed, err := url.Parse(link[1])
	require.NoError(t, err)
	code := parsed.Query().Get("token")
	require.NotEmpty(t, code)
	verified, err := common.VerifyCodeWithKey(key, code, common.EmailVerificationPurpose)
	require.NoError(t, err)
	assert.False(t, verified, "password reset tokens must not authorize email verification")
	verified, err = common.VerifyCodeWithKey(emailVerificationKey("reset@example.test", 7), code, common.PasswordResetPurpose)
	require.NoError(t, err)
	assert.False(t, verified, "a rolling upgrade must not let an older node redeem a bound reset")
	body := fmt.Sprintf(`{"email":"Reset@Example.TEST","token":%q}`, code)
	common.PasswordLoginEnabled = false
	blocked := verificationRequest(SendPasswordResetEmail, 7, 0, "/reset/send?email=reset@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, false, verificationResponse(t, blocked)["success"])
	assert.Empty(t, smtp.messages)
	blocked = verificationRequest(ResetPassword, 7, 0, "/reset", body)
	assert.Equal(t, false, verificationResponse(t, blocked)["success"])
	common.PasswordLoginEnabled = true
	response = verificationRequest(ResetPassword, 8, 0, "/reset", body)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	response = verificationRequest(ResetPassword, 7, 0, "/reset", body)
	require.Equal(t, true, verificationResponse(t, response)["success"], response.Body.String())
	var untouched model.User
	require.NoError(t, db.Where("site_id = ?", 8).First(&untouched).Error)
	assert.Equal(t, "old-hash", untouched.Password)
	response = verificationRequest(ResetPassword, 7, 0, "/reset", body)
	assert.Equal(t, false, verificationResponse(t, response)["success"])

	body = issueResetRequest(t, smtp, 7, "reset@example.test")
	var payload PasswordResetRequest
	require.NoError(t, common.Unmarshal([]byte(body), &payload))
	var attempted atomic.Bool
	callback := "verification:reject_password_update"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "users" {
			attempted.Store(true)
			tx.AddError(errors.New("forced update failure"))
		}
	}))
	t.Cleanup(func() { db.Callback().Update().Remove(callback) })
	response = verificationRequest(ResetPassword, 7, 0, "/reset", body)
	assert.True(t, attempted.Load())
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	verified, err = common.VerifyCodeWithKey(key, payload.Token, common.PasswordResetPurpose)
	require.NoError(t, err)
	assert.False(t, verified, "a verified token stays consumed after downstream DB failure")
}

func TestSharedVerificationRegisterAndBindDBFailureDoesNotRestoreCode(t *testing.T) {
	for _, operation := range []string{"register", "bind"} {
		t.Run(operation, func(t *testing.T) {
			db, _ := setupSharedVerification(t)
			user := model.User{Username: "bind-db-failure", Password: "old", SiteId: 7}
			require.NoError(t, db.Create(&user).Error)
			key := emailVerificationKey("failure@example.test", 7)
			require.NoError(t, common.RegisterVerificationCodeWithKey(key, "verified", common.EmailVerificationPurpose))
			callback := "verification:reject_" + operation
			reject := func(tx *gorm.DB) {
				if tx.Statement.Table == "users" {
					tx.AddError(errors.New("forced business write failure"))
				}
			}
			var response *httptest.ResponseRecorder
			if operation == "register" {
				require.NoError(t, db.Callback().Create().Before("gorm:create").Register(callback, reject))
				t.Cleanup(func() { db.Callback().Create().Remove(callback) })
				response = verificationRequest(Register, 7, 0, "/register", `{"username":"failure-new","password":"password-123","email":"failure@example.test","verification_code":"verified"}`)
			} else {
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, reject))
				t.Cleanup(func() { db.Callback().Update().Remove(callback) })
				response = verificationRequest(EmailBind, 7, user.Id, "/bind", `{"email":"failure@example.test","code":"verified"}`)
			}
			assert.Equal(t, false, verificationResponse(t, response)["success"])
			verified, err := common.VerifyCodeWithKey(key, "verified", common.EmailVerificationPurpose)
			require.NoError(t, err)
			assert.False(t, verified)
			var changed int64
			require.NoError(t, db.Model(&model.User{}).Where("email = ?", "failure@example.test").Count(&changed).Error)
			assert.Zero(t, changed)
		})
	}
}

func TestSharedVerificationStorageFailurePreventsMailAndAccountMutation(t *testing.T) {
	db, server := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	user := model.User{Username: "existing", Password: "old-hash", Email: "existing@example.test", SiteId: 7}
	require.NoError(t, db.Create(&user).Error)
	server.SetError("ERR forced storage failure")
	response := verificationRequest(SendEmailVerification, 7, 0, "/verify?email=new@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, true, verificationResponse(t, response)["success"])
	assert.NotContains(t, response.Body.String(), common.ErrVerificationStoreUnavailable.Error())
	known := verificationRequest(SendPasswordResetEmail, 7, 0, "/reset/send?email=existing@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	unknown := verificationRequest(SendPasswordResetEmail, 7, 0, "/reset/send?email=absent@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, known.Body.String(), unknown.Body.String(), "storage errors must not reveal account existence")
	assert.Equal(t, true, verificationResponse(t, known)["success"])
	assert.Zero(t, smtp.accepts.Load(), "unconfirmed code storage must never initiate delivery")
	response = verificationRequest(ResetPassword, 7, 0, "/reset", `{"email":"existing@example.test","token":"anything"}`)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, "old-hash", user.Password)
}

func TestSharedVerificationFailedOlderDeliveryPreservesResend(t *testing.T) {
	setupSharedVerification(t)
	smtp := startVerificationSMTP(t, true)
	target := "/verify?email=" + url.QueryEscape("resend@example.test")
	first := verificationRequest(SendEmailVerification, 7, 0, target, "")
	firstMessage := <-smtp.messages
	response := verificationRequest(SendEmailVerification, 7, 0, target, "")
	require.Equal(t, true, verificationResponse(t, response)["success"])
	secondMessage := <-smtp.messages
	close(smtp.gate)
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, first.Body.String(), response.Body.String(), "SMTP outcome must not be observable")
	codePattern := regexp.MustCompile(`<strong>([^<]+)</strong>`)
	oldCode, newCode := codePattern.FindStringSubmatch(firstMessage), codePattern.FindStringSubmatch(secondMessage)
	require.Len(t, oldCode, 2)
	require.Len(t, newCode, 2)
	key := emailVerificationKey("resend@example.test", 7)
	verified, err := common.VerifyCodeWithKey(key, oldCode[1], common.EmailVerificationPurpose)
	require.NoError(t, err)
	assert.False(t, verified)
	verified, err = common.VerifyCodeWithKey(key, newCode[1], common.EmailVerificationPurpose)
	require.NoError(t, err)
	assert.True(t, verified)
}

func TestResetDeliveryUsesUniqueStoredAddressAndRejectsMalformedBody(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	const email = "User+Tag@Example.Test"
	const path = "/reset/send?email=user%2Btag%40example.test"
	require.NoError(t, db.Create(&model.User{Username: "old", Email: email, SiteId: 7, Password: "old", AffCode: "one"}).Error)
	sent := verificationRequest(SendPasswordResetEmail, 7, 0, path, "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, true, verificationResponse(t, sent)["success"])
	require.Len(t, smtp.messages, 1)
	message := <-smtp.messages
	assert.Contains(t, message, "To: "+email+"\n")
	link := regexp.MustCompile(`href='([^']+)'`).FindStringSubmatch(message)
	require.Len(t, link, 2)
	parsed, err := url.Parse(link[1])
	require.NoError(t, err)
	assert.Equal(t, model.NormalizeEmail(email), parsed.Query().Get("email"))
	code := parsed.Query().Get("token")
	require.NotEmpty(t, code)
	malformed := fmt.Sprintf(`{"email":%q,"token":%q} {}`, email, code)
	response := verificationRequest(ResetPassword, 7, 0, "/reset", malformed)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	verified, err := common.VerifyCodeWithKey(passwordResetVerificationKey(email, 7), code, common.PasswordResetPurpose)
	require.NoError(t, err)
	assert.True(t, verified, "malformed data must not consume a valid reset code")

	require.NoError(t, db.Create(&model.User{Username: "duplicate", Email: strings.ToLower(email), SiteId: 7, AffCode: "two"}).Error)
	resp := verificationRequest(SendPasswordResetEmail, 7, 0, path, "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.JSONEq(t, sent.Body.String(), resp.Body.String())
	assert.Empty(t, smtp.messages, "ambiguous emails must not receive a reset link")
}

func issueResetRequest(t *testing.T, smtp *verificationSMTP, siteID int, email string) string {
	t.Helper()
	response := verificationRequest(SendPasswordResetEmail, siteID, 0, "/reset/send?email="+url.QueryEscape(email), "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	require.Equal(t, true, verificationResponse(t, response)["success"])
	require.Len(t, smtp.messages, 1)
	link := regexp.MustCompile(`href='([^']+)'`).FindStringSubmatch(<-smtp.messages)
	require.Len(t, link, 2)
	parsed, err := url.Parse(link[1])
	require.NoError(t, err)
	code := parsed.Query().Get("token")
	require.NotEmpty(t, code)
	return fmt.Sprintf(`{"email":%q,"token":%q}`, email, code)
}

func TestPasswordResetLinkCannotFollowReassignedAddress(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	const siteID = 7
	const email = "transfer@example.test"
	original := model.User{Username: "old-owner", SiteId: siteID, Email: email, Password: "old-hash", AffCode: "old-owner", AuthVersion: 4}
	next := model.User{Username: "new-owner", SiteId: siteID, Email: "other@example.test", Password: "new-hash", AffCode: "new-owner", AuthVersion: 8}
	require.NoError(t, db.Create(&original).Error)
	require.NoError(t, db.Create(&next).Error)
	redeem := func(body string) map[string]any {
		t.Helper()
		return verificationResponse(t, verificationRequest(ResetPassword, siteID, 0, "/reset", body))
	}

	stale := issueResetRequest(t, smtp, siteID, email)
	require.NoError(t, model.BindUserEmail(original.Id, "moved@example.test"))
	require.NoError(t, model.BindUserEmail(next.Id, email))
	invalid := redeem(`{"email":"transfer@example.test","token":"invalid"}`)
	require.Equal(t, false, invalid["success"])
	assert.Equal(t, invalid, redeem(stale), "a stale link should reveal nothing about the new owner")
	for _, owner := range []model.User{original, next} {
		var persisted model.User
		require.NoError(t, db.First(&persisted, owner.Id).Error)
		assert.Equal(t, owner.Password, persisted.Password)
		assert.Equal(t, owner.AuthVersion, persisted.AuthVersion)
	}

	fresh := issueResetRequest(t, smtp, siteID, email)
	assert.Equal(t, invalid, redeem(stale), "the old link must not consume a new reset")
	require.Equal(t, true, redeem(fresh)["success"])
	assert.Equal(t, invalid, redeem(fresh))
	var changed model.User
	require.NoError(t, db.First(&changed, next.Id).Error)
	assert.NotEqual(t, next.Password, changed.Password)
	assert.Equal(t, next.AuthVersion+1, changed.AuthVersion)
}

func TestPasswordResetLinkRejectsReusedIDAndLegacyCode(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	const email = "reused@example.test"
	first := model.User{Username: "same-name", Email: email, Password: "hash", AffCode: "first"}
	require.NoError(t, db.Create(&first).Error)
	stale := issueResetRequest(t, smtp, 0, email)
	require.NoError(t, db.Unscoped().Delete(&first).Error)
	// Simulate reuse of the primary key even within the same timestamp second.
	replacement := model.User{Id: first.Id, Username: first.Username, SiteId: 0, CreatedAt: first.CreatedAt,
		Email: email, Password: first.Password, AuthVersion: first.AuthVersion, AffCode: "second"}
	require.NoError(t, db.Create(&replacement).Error)
	redeem := func(body string) map[string]any {
		t.Helper()
		return verificationResponse(t, verificationRequest(ResetPassword, 0, 0, "/reset", body))
	}
	invalid := redeem(`{"email":"reused@example.test","token":"invalid"}`)
	assert.Equal(t, invalid, redeem(stale))
	legacyKey := emailVerificationKey(email, 0)
	require.NoError(t, common.RegisterVerificationCodeWithKey(legacyKey, "legacy", common.PasswordResetPurpose))
	assert.Equal(t, invalid, redeem(`{"email":"reused@example.test","token":"legacy"}`))
	var untouched model.User
	require.NoError(t, db.First(&untouched, replacement.Id).Error)
	assert.Equal(t, replacement.Password, untouched.Password)
	assert.Equal(t, replacement.AuthVersion, untouched.AuthVersion)
}

func TestPasswordResetTokenBindsUserIDAndVersion(t *testing.T) {
	user := model.User{Id: 10, SiteId: 7, AuthVersion: 1}
	token := user.PasswordResetToken("nonce")
	other := user
	other.Id++
	assert.NotEqual(t, token, other.PasswordResetToken("nonce"))
	user.AuthVersion++
	assert.NotEqual(t, token, user.PasswordResetToken("nonce"))
}

func TestPasswordResetFailedDeliveryRevokesBoundToken(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, true)
	close(smtp.gate) // Reject the first delivery after reading the message.
	user := model.User{Username: "reject", SiteId: 7, Email: "reject@example.test", Password: "old-hash"}
	require.NoError(t, db.Create(&user).Error)
	request := issueResetRequest(t, smtp, user.SiteId, user.Email)
	response := verificationRequest(ResetPassword, user.SiteId, 0, "/reset", request)
	assert.Equal(t, false, verificationResponse(t, response)["success"])
	var current model.User
	require.NoError(t, db.First(&current, user.Id).Error)
	assert.Equal(t, user.Password, current.Password)
	assert.Equal(t, user.AuthVersion, current.AuthVersion)
}

func TestVerificationDeliveryHidesTakenAddressesAndKeepsAuthenticatedBinding(t *testing.T) {
	db, _ := setupSharedVerification(t)
	smtp := startVerificationSMTP(t, false)
	u := model.User{Username: "registered", SiteId: 7, Email: "taken@example.test"}
	require.NoError(t, db.Create(&u).Error)
	taken := verificationRequest(SendEmailVerification, 7, 0, "/verify?email=taken@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Zero(t, smtp.accepts.Load())
	otherSite := verificationRequest(SendEmailVerification, 8, 0, "/verify?email=taken@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, taken.Body.String(), otherSite.Body.String())
	require.Len(t, smtp.messages, 1)

	common.RegisterEnabled = false
	closed := verificationRequest(SendEmailVerification, 7, 0, "/verify?email=new@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, false, verificationResponse(t, closed)["success"])
	require.Len(t, smtp.messages, 1)
	binding := verificationRequest(SendEmailVerification, 7, u.Id, "/verify?email=new@example.test", "")
	require.NoError(t, WaitForAccountEmails(t.Context()))
	assert.Equal(t, true, verificationResponse(t, binding)["success"])
	require.Len(t, smtp.messages, 2)
}
