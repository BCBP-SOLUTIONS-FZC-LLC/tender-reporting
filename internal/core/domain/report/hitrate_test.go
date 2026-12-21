package report

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildJSON(t *testing.T, report any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(report)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestHitRateShowsEachOutcomeApartAndTheRateOfWonOverWonPlusLost(t *testing.T) {
	rows := []HitRateRow{{Submitted: 20, Won: 6, Lost: 2, WithdrawnByCounterparty: 4, Lapsed: 3, Awaiting: 5}}

	doc := buildJSON(t, BuildHitRate(Request{Report: HitRate, By: ByAll}, asOf, rows))

	assert.Equal(t, "hit-rate", doc["report"])
	assert.Equal(t, "all", doc["by"])
	groups := groupsOf(t, doc)
	require.Len(t, groups, 1)
	assert.Equal(t, map[string]any{
		"submitted": float64(20), "won": float64(6), "lost": float64(2), "withdrawn_by_counterparty": float64(4),
		"lapsed": float64(3), "awaiting": float64(5), "rate": 0.75,
	}, groups[0])
}

func TestHitRateOfNoWonAndNoLostIsNullAndAZeroCountStaysShown(t *testing.T) {
	rows := []HitRateRow{{Submitted: 4, Lapsed: 4}}

	groups := groupsOf(t, buildJSON(t, BuildHitRate(Request{Report: HitRate, By: ByAll}, asOf, rows)))

	assert.Contains(t, groups[0], "rate")
	assert.Nil(t, groups[0]["rate"])
	assert.EqualValues(t, 0, groups[0]["won"])
}

func TestHitRateSuppressesAGroupOfFewerThanThreeAndKeepsItsKey(t *testing.T) {
	client := uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	rows := []HitRateRow{
		{Key: Key{ClientID: &client}, Submitted: 2, Won: 1, Lost: 1},
		{Key: Key{}, Submitted: 3, Won: 3},
	}

	groups := groupsOf(t, buildJSON(t, BuildHitRate(Request{Report: HitRate, By: ByClient}, asOf, rows)))

	require.Len(t, groups, 2)
	assert.Equal(t, map[string]any{"client_id": client.String(), "suppressed": true}, groups[0])
	assert.Contains(t, groups[1], "client_id", "a Tender with no client groups under a null key, last")
	assert.Nil(t, groups[1]["client_id"])
	assert.InDelta(t, 1.0, groups[1]["rate"], 0)
}

func TestHitRateOfNoGroupsAnswersAnEmptyList(t *testing.T) {
	doc := buildJSON(t, BuildHitRate(Request{Report: HitRate, By: BySector}, asOf, nil))

	assert.Equal(t, []any{}, doc["groups"])
}
