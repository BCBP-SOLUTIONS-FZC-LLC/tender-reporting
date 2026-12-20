package report

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOutcomeReasonsCountsByFinalStateAndReasonAndSuppressesBelowThree(t *testing.T) {
	rows := []ReasonRow{
		{FinalState: "lost", Reason: nil, Tenders: 4},
		{FinalState: "lost", Reason: str("price"), Tenders: 9},
		{FinalState: "declined", Reason: str("capacity"), Tenders: 2},
		{FinalState: "lost", Reason: str("incumbent"), Tenders: 3},
	}

	doc := buildJSON(t, BuildOutcomeReasons(Request{Report: OutcomeReasons}, asOf, rows))

	assert.Equal(t, "outcome-reasons", doc["report"])
	assert.Nil(t, doc["by"])
	groups := groupsOf(t, doc)
	require.Len(t, groups, 4)
	assert.Equal(t, map[string]any{"final_state": "declined", "reason_category": "capacity", "suppressed": true}, groups[0])
	assert.Equal(t, map[string]any{"final_state": "lost", "reason_category": "incumbent", "count": float64(3)}, groups[1])
	assert.Equal(t, map[string]any{"final_state": "lost", "reason_category": "price", "count": float64(9)}, groups[2])
	assert.Equal(t, map[string]any{"final_state": "lost", "reason_category": nil, "count": float64(4)}, groups[3], "no reason sorts last and is shown as null")
}

func TestOutcomeReasonsOfNothingAnswersNoGroups(t *testing.T) {
	doc := buildJSON(t, BuildOutcomeReasons(Request{Report: OutcomeReasons}, asOf, nil))

	assert.Equal(t, []any{}, doc["groups"])
}
