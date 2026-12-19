package riskengine

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOmniTurnExtractsCurrentUserText(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"chat", `{"messages":[{"role":"system","content":"policy"},{"role":"user","content":"history"},{"role":"assistant","content":"answer"},{"role":"user","content":"first"},{"role":"user","content":[{"type":"text","text":"second"},{"type":"text","text":"third"}]}],"tools":[{"name":"tool"}]}`, "first\nsecond\nthird"},
		{"chat tool followup", `{"messages":[{"role":"user","content":"task"},{"role":"assistant","tool_calls":[{"arguments":"{}"}]},{"role":"tool","content":"tool output"}]}`, "task"},
		{"claude", `{"system":[{"text":"policy"}],"messages":[{"role":"user","content":"history"},{"role":"assistant","content":[{"type":"tool_use","id":"abc"}]},{"role":"user","content":[{"type":"tool_result","content":"tool output"},{"type":"text","text":"new request"}]}]}`, "new request"},
		{"claude tool followup", `{"messages":[{"role":"user","content":"task"},{"role":"assistant","content":[{"type":"tool_use","id":"abc"}]},{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"result"}]}]}]}`, "task"},
		{"responses", `{"instructions":"policy","input":[{"role":"developer","content":"rule"},{"role":"user","content":"task"},{"type":"function_call","arguments":"{}"},{"type":"function_call_output","output":"result"},{"role":"user","type":"message","content":[{"type":"input_text","text":"finish this"}]}],"text":{"format":{"type":"json_object"}}}`, "finish this"},
		{"responses plain", `{"instructions":"policy","input":"less \u003c more"}`, "less < more"},
		{"legacy prompt", `{"prompt":"  keep spacing  "}`, "  keep spacing  "},
		{"gemini", `{"systemInstruction":{"parts":[{"text":"policy"}]},"contents":[{"role":"user","parts":[{"text":"history"}]},{"role":"model","parts":[{"text":"reply"}]},{"parts":[{"functionResponse":{"response":{"text":"result"}}},{"text":"ask"}]},{"role":"user","parts":[{"text":"again"}]}]}`, "ask\nagain"},
		{"media gap handled separately", `{"messages":[{"role":"user","content":[{"type":"text","text":"first"},null,{"type":"text","text":"last"}]}]}`, "first\nlast"},
		{"continuation", `{"messages":[{"role":"user","content":"question"},{"role":"assistant","content":"response"},{"role":"user","content":"Continue!"}]}`, "question\nresponse\nContinue!"},
		{"repeated continuation", `{"messages":[{"role":"user","content":"task"},{"role":"assistant","content":"first"},{"role":"user","content":"请继续写"},{"role":"assistant","content":"second"},{"role":"user","content":"继续吧"},{"role":"assistant","content":"third"},{"role":"user","content":"接着说"},{"role":"user","content":"Continue please!"}]}`, "task\nthird\n接着说\nContinue please!"},
		{"claude continuation", `{"messages":[{"role":"user","content":"question"},{"role":"assistant","content":[{"type":"thinking","thinking":"private"},{"type":"text","text":"answer"},{"type":"tool_use","input":"private"}]},{"role":"user","content":"继续写"}]}`, "question\nanswer\n继续写"},
		{"responses continuation during a tool loop", `{"input":[{"role":"user","content":"question"},{"role":"assistant","content":[{"type":"output_text","text":"response"}]},{"role":"user","content":"继续"},{"type":"function_call","arguments":"{}"},{"type":"function_call_output","output":"tool result"}]}`, "question\nresponse\n继续"},
		{"unrelated short request", `{"messages":[{"role":"user","content":"question"},{"role":"assistant","content":"response"},{"role":"user","content":"hi"}]}`, "hi"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := omniTurn(tc.body)
			require.True(t, ok)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestOmniTurnPreservesLongUserInputAndBoundsOnlyContinuationContext(t *testing.T) {
	long := strings.Repeat("原", 3000) + "中间" + strings.Repeat("文", 3000)
	body := `{"contents":[{"role":"user","parts":[{"text":"` + long + `"}]}`
	got, ok := omniTurn(body + `]}`)
	require.True(t, ok)
	assert.Equal(t, long, got)

	got, ok = omniTurn(body + `,{"role":"model","parts":[{"text":"` + strings.Repeat("好", 3000) + `"}]},{"parts":[{"text":"继续"}]}]}`)
	require.True(t, ok)
	assert.True(t, utf8.ValidString(got))
	assert.LessOrEqual(t, len(got), 256+2+len("继续"))
	assert.Contains(t, got, "文\n好")
	assert.True(t, strings.HasSuffix(got, "\n继续"))
}

func TestOmniTurnFallsBackOnAmbiguousOrUnrecognizedInput(t *testing.T) {
	for _, body := range []string{
		`{"input":"one","messages":[{"role":"user","content":"two"}]}`,
		`{"input":"one","Input":"two"}`,
		`{"prompt":"prefix","suffix":"suffix"}`,
		`{"input":[{"role":"user","content":"old"},{"type":"unknown","text":"new"}]}`,
		`{"messages":[{"role":"user","content":"old"},{"role":"assistant","content":"prefill"}]}`,
		`{"messages":[{"role":"user","content":"old"},{"role":"user","content":[{"type":"unknown","text":"new"}]}]}`,
		`{"messages":[{"role":"user","content":"old"},{"role":"user","content":[null]}]}`,
		`{"messages":[{"role":"user","content":"old"},{"role":"user","content":"  "}]}`,
		`{"messages":[{"role":"user","content":"first","content":"second"}]}`,
		`{"messages":[{"role":"user","content":[{"type":"text","text":"one","Text":"two"}]}]}`,
		`{"messages":[{"role":"user","role":"assistant","content":"conflict"}]}`,
		`{"contents":[{"parts":[{"text":"text","functionResponse":{"name":"tool"}}]}]}`,
		`{"contents":[{"type":"unknown","parts":[{"text":"ignored"}]}]}`,
		`{"contents":[{"parts":[{"text":"hello"},{"unknown":"value"}]}]}`,
		`{"input":[{"type":"function_call_output","output":"tool output"}]}`,
		`{"messages":[{"role":"system","content":"instruction"}]}`,
		`{"prompt":["one","two"]}`,
		`{"instructions":"only"}`,
		`{}`,
	} {
		_, ok := omniTurn(body)
		assert.False(t, ok, body)
	}
}
