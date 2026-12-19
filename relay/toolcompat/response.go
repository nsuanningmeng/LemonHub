package toolcompat

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

var (
	ErrResponseTooLarge    = errors.New("upstream tool response exceeds compatibility limits")
	ErrToolChoiceViolation = errors.New("upstream returned a function call outside the requested tool choice")
)

func ResponseError(err error) *types.NewAPIError {
	return ResponseErrorWithCode(err, types.ErrorCodeBadResponseBody)
}

func ResponseErrorWithCode(err error, code types.ErrorCode) *types.NewAPIError {
	// The provider already generated a response. Retrying a forbidden call
	// can repeat the same generation and trigger a new probe on every retry.
	if errors.Is(err, ErrResponseTooLarge) || errors.Is(err, ErrToolChoiceViolation) || errors.Is(err, ErrInvalidCall) || errors.Is(err, ErrRequiredCall) {
		return types.NewOpenAIError(err, code, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return types.NewOpenAIError(err, code, http.StatusBadGateway)
}

// ResolveText receives only completed, unfiltered answers. An ordinary auto
// reply gives no evidence for or against native function calling.
func (p *Policy) ResolveText(text string) ([]dto.ToolCallResponse, error) {
	if (p.NativeOnly || p.Allowed == nil) && !p.Required {
		return nil, nil
	}
	if len(text) > MaxCallBytes && (p.Required || p.PossiblePrefix(text[:MaxCallBytes])) {
		return nil, ErrResponseTooLarge
	}
	if calls := p.Parse(text); len(calls) > 0 {
		p.RepairedText = p.Repair
		p.ValidCall()
		return calls, nil
	}
	text = strings.TrimSpace(text)
	tagged := len(p.Allowed) > 0 && (strings.HasPrefix(text, "<tool_call>") || strings.HasPrefix(text, "<tool_calls>"))
	if p.Required {
		reason := "missing_required"
		if p.NativeOnly && len(text) <= MaxCallBytes {
			// Collect evidence only: text is never promoted on a cold route.
			repair := *p
			repair.NativeOnly, repair.Repair = false, true
			if len(repair.Parse(text)) != 0 {
				reason = "text_call"
			}
		}
		p.failure(reason)
		return nil, ErrRequiredCall
	}
	if tagged {
		p.failure("invalid_call")
	}
	return nil, nil
}

// CheckNative also applies to providers that emit structured tool calls
// despite having been sent a prompt-only request. Count starts at one.
func (p *Policy) CheckNative(name string, count int) error {
	if p.Allowed == nil || p.Allowed[name] && (count == 1 || p.Parallel) {
		return nil
	}
	p.failure("choice_violation")
	return ErrToolChoiceViolation
}

func (p *Policy) EmbeddedError(body []byte) bool {
	return p.StreamError(body, false)
}

// An explicit SSE error event may carry a top-level message without
// an error wrapper. Never treat ordinary bare JSON as such an event.
func (p *Policy) StreamError(body []byte, errorEvent bool) bool {
	switch ClassifyRejection(http.StatusBadRequest, body) {
	case RejectFunctions:
		p.failure("unsupported")
	case RejectOptions:
		p.failure("options_unsupported")
	default:
		if p.Required && RequiredCallError(body, errorEvent) {
			p.failure("missing_required")
		} else {
			return false
		}
	}
	return true
}

const MaxResponseBytes = 16 << 20

// CheckResponseValues bounds expansion into dynamic arguments, provider errors
// and annotations before decoding a native response or an individual SSE frame.
func CheckResponseValues(root gjson.Result) error {
	const maxValues = 65536
	const maxDepth = 64
	// Even a one-byte JSON value needs a separator or a closing delimiter.
	// Ordinary deltas cannot reach either limit. Avoid walking them twice.
	if len(root.Raw) < 2*maxValues && strings.Count(root.Raw, "[")+strings.Count(root.Raw, "{") < maxDepth {
		return nil
	}
	remaining := maxValues
	return checkResponseValues(root, &remaining, maxDepth)
}

func checkResponseValues(value gjson.Result, remaining *int, depth int) error {
	if *remaining == 0 || depth < 0 {
		return ErrResponseTooLarge
	}
	*remaining--
	if value.Type != gjson.JSON {
		return nil
	}
	var err error
	value.ForEach(func(_, child gjson.Result) bool {
		err = checkResponseValues(child, remaining, depth-1)
		return err == nil
	})
	return err
}

func LimitResponse(resp *http.Response, stream bool) *ResponseBody {
	limit := MaxResponseBytes
	if stream {
		limit = 64 << 20
	}
	body := &ResponseBody{ReadCloser: resp.Body, remaining: limit, stream: stream}
	resp.Body = body
	return body
}

func (b *ResponseBody) Overflowed() bool { return b.overflow.Load() }

// Limit the wire read itself, including oversized SSE lines and comments
// that a frame callback would not see. An overflow must never look like EOF.
type ResponseBody struct {
	io.ReadCloser
	remaining int
	stream    bool
	lineBytes int
	overflow  atomic.Bool
}

func (b *ResponseBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p[:min(len(p), b.remaining+1)])
	if n > b.remaining {
		b.overflow.Store(true)
		return 0, ErrResponseTooLarge
	}
	if b.stream {
		// The shared scanner permits much larger lines. Stop oversized
		// frames (including ignored comments) before allocating those buffers.
		for part := p[:n]; len(part) > 0; {
			line, rest, newline := bytes.Cut(part, []byte{'\n'})
			b.lineBytes += len(line)
			if b.lineBytes > MaxResponseBytes+len("data: \r") {
				b.overflow.Store(true)
				return 0, ErrResponseTooLarge
			}
			if newline {
				b.lineBytes = 0
			}
			part = rest
		}
	}
	b.remaining -= n
	return n, err
}
