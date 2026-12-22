package common

import (
	"fmt"
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
)

func TestPublicNetworkErrors(t *testing.T) {
	err := fmt.Errorf("fetch: %w", &url.Error{Op: "Get", URL: "https://private.invalid/?token=hidden", Err: fmt.Errorf("EOF")})
	assert.Equal(t, kitutil.NetworkErrorMessage, PublicErrorMessage(err))
	assert.Contains(t, err.Error(), "token=hidden")
	raw := `{"amount":9007199254740993, "url":"http://192.0.2.1:3000", "errors":[{"message":"dial tcp 192.0.2.1:443: refused","port":443}],"info":{"reason":"MOVED 21 redis:6379"},"message":"invalid model"}`
	want := `{"amount":9007199254740993, "url":"http://192.0.2.1:3000", "errors":[{"message":"Network connection failed or server not responding","port":null}],"info":{"reason":"Network connection failed or server not responding"},"message":"invalid model"}`
	assert.Equal(t, want, PublicErrorFieldsJSON(raw))
	assert.Equal(t, want, PublicErrorFieldsJSON(want))
}
