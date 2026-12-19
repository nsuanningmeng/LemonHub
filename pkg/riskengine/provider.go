package riskengine

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

const (
	omni            = "omni"
	jev             = "jev"
	maxRequestBytes = 8 << 20
	maxReplyBytes   = 1 << 20
)

type question struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

type jevRequest struct {
	Model     string              `json:"model"`
	State     string              `json:"state"`
	Questions map[string]question `json:"questions"`
}

type jevReply struct {
	Model   string `json:"model"`
	Answers map[string]struct {
		Type string   `json:"type"`
		Noul *float64 `json:"noul"`
	} `json:"answers"`
}

type omniReply struct {
	Model   string `json:"model"`
	Results []struct {
		Categories map[string]*bool    `json:"categories"`
		Scores     map[string]*float64 `json:"category_scores"`
		Applied    map[string][]string `json:"category_applied_input_types"`
	} `json:"results"`
}

func validScore(score *float64) bool {
	return score != nil && !math.IsNaN(*score) && *score >= 0 && *score <= 1
}

func parseJev(data []byte, model string) (map[string]float64, string) {
	var response jevReply
	if common.Unmarshal(data, &response) != nil || response.Model != model || len(response.Answers) == 0 {
		return nil, "invalid_response"
	}
	scores := make(map[string]float64, len(response.Answers))
	for id, answer := range response.Answers {
		if (answer.Type == "" || answer.Type == "noul") && validScore(answer.Noul) {
			scores[id] = *answer.Noul
		}
	}
	return scores, ""
}

// Send exactly one text input per call. Do not interpret unrelated flags or
// silently assign results from a different input to this slice of the request.
func parseOmni(data []byte, model string) (map[string]float64, string) {
	var response omniReply
	if common.Unmarshal(data, &response) != nil || response.Model != model || len(response.Results) != 1 {
		return nil, "invalid_response"
	}
	result := response.Results[0]
	scores := make(map[string]float64, len(result.Scores))
	for name, score := range result.Scores {
		if !validScore(score) || (result.Categories != nil && result.Categories[name] == nil) {
			continue
		}
		if result.Applied != nil && !slices.Contains(result.Applied[name], "text") {
			continue
		}
		scores[name] = *score
	}
	return scores, ""
}

func endpoint(base, provider string) (string, error) {
	target, err := riskcfg.ParseNodeURL(base)
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(strings.TrimRight(target.Path, "/"), "/v1")
	switch provider {
	case jev:
		target.Path = path + "/v1/systemone"
	case omni:
		target.Path = path + "/v1/moderations"
	default:
		return "", errors.New("invalid_provider")
	}
	return target.String(), nil
}

// Only fixed reason codes leave the adapter: transport errors may contain URLs
// and remote error bodies can contain customer text or credentials.
func post(ctx context.Context, client *http.Client, address, key string, payload []byte, submitted *atomic.Bool) ([]byte, string) {
	if len(payload) > maxRequestBytes || len(key) == 0 {
		return nil, "invalid_request"
	}
	if submitted != nil {
		ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				submitted.Store(true)
			}
		}})
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(payload))
	if err != nil {
		return nil, "invalid_request"
	}
	request.Header.Set("Authorization", "Bearer "+key)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept-Encoding", "identity")
	if ctx.Err() != nil {
		return nil, "cancelled"
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, "connection_error"
	}
	defer response.Body.Close()
	if submitted != nil {
		// Custom transports may return a response without running httptrace.
		submitted.Store(true)
	}
	if response.StatusCode != http.StatusOK {
		return nil, "http_" + strconv.Itoa(response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxReplyBytes+1))
	if err != nil || len(data) > maxReplyBytes {
		return nil, "invalid_response"
	}
	return data, ""
}
