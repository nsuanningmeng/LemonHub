package model

import "testing"

func TestMySQLAuthAndChannelTagCompatibility(t *testing.T) {
	db := setupMySQLCompatibilityDB(t, "MYSQL_AUTH_CHANNEL_TEST_DSN", "lemonhub_auth_channel_test_", &User{}, &UserSession{}, &Channel{}, &Ability{})
	t.Run("email collation", func(t *testing.T) { checkExactAccountEmail(t, db) })
	t.Run("transactional channel tags", func(t *testing.T) { checkBatchSetChannelTag(t, db) })
}
