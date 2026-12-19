package riskgate

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/riskcfg"
	"github.com/stretchr/testify/assert"
)

func TestOmniInputSummaryCountsCompleteSelectionsOnce(t *testing.T) {
	m := measurements{counts: map[string]int64{}}
	turn := riskcfg.Result{Result: "pass", Scores: []riskcfg.Score{
		{Provider: "omni", OmniCurrentTurn: true, End: 20},
		{Provider: "omni", OmniCurrentTurn: true, Start: 14, End: 30},
		{Provider: "omni", OmniCurrentTurn: true, Start: 14, End: 30},
		{Provider: "jev", End: 300},
	}}
	m.omniSelection(300, turn)
	m.omniSelection(80, riskcfg.Result{Result: "review", Scores: []riskcfg.Score{{Provider: "omni", End: 80}}})
	m.omniSelection(900, riskcfg.Result{Result: "pass", Scores: []riskcfg.Score{
		{Provider: "omni", OmniCurrentTurn: true, OmniOmittedBytes: 200, End: 300},
		{Provider: "omni", OmniCurrentTurn: true, OmniOmittedBytes: 200, Start: 500, End: 800},
	}})
	turn.Result = "fault"
	m.omniSelection(300, turn)
	turn.Result = "block"
	turn.Missing = []string{"incomplete"}
	m.omniSelection(300, turn)
	m.omniSelection(300, riskcfg.Result{Result: "block", Scores: []riskcfg.Score{{Provider: "jev", End: 300}}})
	assert.Equal(t, map[string]int64{
		"omni_current_turn": 2, "omni_full_fallback": 1, "omni_clipped": 1,
		"omni_source_bytes": 1280, "omni_selected_bytes": 710,
	}, m.counts)
}
