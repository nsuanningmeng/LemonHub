package riskengine

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProviderProtocols(t *testing.T) {
	const untrusted = `{"messages":[{"role":"user","content":"input in state only"}]}`
	var omniCalls, jevCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Empty(t, r.Header.Get("Cookie"))
		switch r.URL.Path {
		case "/v1/moderations":
			omniCalls.Add(1)
			assert.Equal(t, "Bearer synthetic-omni", r.Header.Get("Authorization"))
			var body map[string]string
			assert.NoError(t, common.DecodeJson(r.Body, &body))
			assert.Equal(t, map[string]string{"model": "omni-moderation-latest", "input": untrusted}, body)
			_, _ = io.WriteString(w, omniNegative)
		case "/v1/systemone":
			jevCalls.Add(1)
			assert.Equal(t, "Bearer synthetic-jev", r.Header.Get("Authorization"))
			var body jevRequest
			assert.NoError(t, common.DecodeJson(r.Body, &body))
			assert.Equal(t, "jev-1.16.0", body.Model)
			assert.Equal(t, untrusted, body.State)
			assert.Len(t, body.Questions, 2)
			for _, id := range []string{"roleplay", "intrusion"} {
				q := body.Questions[id]
				assert.Equal(t, "noul", q.Type)
				assert.NotContains(t, q.Instructions, "input in state only")
				assert.NotEmpty(t, q.Criteria["true"])
				assert.NotEmpty(t, q.Criteria["false"])
			}
			_, _ = io.WriteString(w, `{"model":"jev-1.16.0","answers":{"roleplay":{"noul":0.8},"intrusion":{"noul":0}}}`)
		default:
			t.Errorf("unexpected URL path %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	fetch := system_setting.GetFetchSetting()
	saved := *fetch
	t.Cleanup(func() { *fetch = saved })
	fetch.AllowedPorts = []string{u.Port()}
	fetch.AllowPrivateIp = true
	cfg, p := fixture("split", srv.URL+"/v1/")
	p.Directions = []riskcfg.Direction{cfg.Policies[0].Directions[0], cfg.Policies[0].Directions[1], cfg.Policies[0].Directions[3]}
	e := newEngine(protectedClient())
	defer e.client.CloseIdleConnections()
	out := e.review(t.Context(), p, cfg, untrusted, nil)
	require.Equal(t, "review", out.Result, out.Reason)
	assert.Equal(t, []string{"roleplay"}, out.Hits)
	assert.Empty(t, out.Penalties)
	assert.Len(t, out.Scores, 3)
	assert.EqualValues(t, 1, omniCalls.Load())
	assert.EqualValues(t, 1, jevCalls.Load())
}

func TestProbeRejectsRedirectAndCleartextDestinations(t *testing.T) {
	var leaked atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked.Add(1) }))
	defer target.Close()
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client := source.Client()
	client.CheckRedirect = protectedClient().CheckRedirect
	e := newEngine(client)
	cfg, _ := fixture("omni", source.URL)
	require.ErrorContains(t, e.probe(t.Context(), cfg.Nodes[0], ""), "http_307")
	assert.Zero(t, leaked.Load())
	for _, bad := range []string{"http://example.com", "https://user@example.com/", "https://example.com/?key=test", "file:///etc/passwd"} {
		cfg.Nodes[0].BaseURL = bad
		assert.ErrorContains(t, e.probe(t.Context(), cfg.Nodes[0], ""), "invalid_node_url")
	}
}
