package report

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var asOf = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

func pipelineJSON(t *testing.T, in PipelineInput, conv *Converter) map[string]any {
	t.Helper()
	raw, err := json.Marshal(BuildPipeline(Request{Report: Pipeline, BaseTotal: conv != nil}, asOf, in, conv))
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func groupsOf(t *testing.T, doc map[string]any) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, g := range doc["groups"].([]any) {
		out = append(out, g.(map[string]any))
	}
	return out
}

func TestPipelineGroupsEachStateWithItsCountAndItsValuePerCurrency(t *testing.T) {
	in := PipelineInput{Cells: []PipelineCell{
		{State: "won", Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "300")},
		{State: "active", Currency: str("USD"), Tenders: 4, Valued: 3, Sum: rat(t, "1000.505")},
		{State: "active", Currency: str("EUR"), Tenders: 5, Valued: 5, Sum: rat(t, "50")},
		{State: "active", Tenders: 1},
	}}

	doc := pipelineJSON(t, in, nil)

	assert.Equal(t, "pipeline", doc["report"])
	assert.Nil(t, doc["from"])
	assert.Nil(t, doc["by"])
	assert.NotContains(t, doc, "base_currency")
	groups := groupsOf(t, doc)
	require.Len(t, groups, 2)
	assert.Equal(t, "active", groups[0]["state"])
	assert.EqualValues(t, 10, groups[0]["count"], "tenders with no currency or value are counted")
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "amount": "50.00"},
		map[string]any{"currency": "USD", "amount": "1000.50"},
	}, groups[0]["values"])
	assert.Equal(t, "won", groups[1]["state"])
	assert.NotContains(t, groups[0], "held_from", "only the on hold group has it")
}

func TestPipelineSuppressesAGroupAndACurrencyEntryBelowThreeTenders(t *testing.T) {
	in := PipelineInput{Cells: []PipelineCell{
		{State: "received", Currency: str("USD"), Tenders: 2, Valued: 2, Sum: rat(t, "10")},
		{State: "submitted", Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "30")},
		{State: "submitted", Currency: str("EUR"), Tenders: 2, Valued: 2, Sum: rat(t, "20")},
	}}

	groups := groupsOf(t, pipelineJSON(t, in, nil))

	require.Len(t, groups, 2)
	assert.Equal(t, map[string]any{"state": "received", "suppressed": true}, groups[0])
	assert.EqualValues(t, 5, groups[1]["count"])
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "suppressed": true},
		map[string]any{"currency": "USD", "amount": "30.00"},
	}, groups[1]["values"])
}

func TestPipelineCountsTheOnHoldGroupByTheStateItWasHeldFrom(t *testing.T) {
	in := PipelineInput{
		Cells: []PipelineCell{{State: "on_hold", Tenders: 8}},
		Held:  []HeldFromCell{{State: "assessing", Tenders: 5}, {State: "active", Tenders: 3}},
	}

	groups := groupsOf(t, pipelineJSON(t, in, nil))

	assert.Equal(t, []any{
		map[string]any{"state": "active", "count": float64(3)},
		map[string]any{"state": "assessing", "count": float64(5)},
	}, groups[0]["held_from"])
}

func TestPipelineSuppressesEveryHeldFromEntryWhenOneIsBelowThree(t *testing.T) {
	in := PipelineInput{
		Cells: []PipelineCell{{State: "on_hold", Tenders: 7}},
		Held:  []HeldFromCell{{State: "assessing", Tenders: 5}, {State: "active", Tenders: 2}},
	}

	groups := groupsOf(t, pipelineJSON(t, in, nil))

	assert.EqualValues(t, 7, groups[0]["count"])
	assert.Equal(t, []any{
		map[string]any{"state": "active", "suppressed": true},
		map[string]any{"state": "assessing", "suppressed": true},
	}, groups[0]["held_from"])
}

func TestPipelineOnHoldWithNothingHeldFromAnswersAnEmptyBreakdown(t *testing.T) {
	groups := groupsOf(t, pipelineJSON(t, PipelineInput{Cells: []PipelineCell{{State: "on_hold", Tenders: 3}}}, nil))

	assert.Equal(t, []any{}, groups[0]["held_from"])
}

func TestPipelineCapacityCountsActiveAndOnHoldHeldFromActive(t *testing.T) {
	in := PipelineInput{
		Cells: []PipelineCell{{State: "active", Tenders: 4}, {State: "on_hold", Tenders: 9}, {State: "won", Tenders: 50}},
		Held:  []HeldFromCell{{State: "active", Tenders: 3}, {State: "assessing", Tenders: 6}},
	}

	doc := pipelineJSON(t, in, nil)

	assert.Equal(t, map[string]any{"count": float64(7)}, doc["capacity_used"])
}

func TestPipelineCapacityBelowThreeIsSuppressedAndNoneIsToo(t *testing.T) {
	below := pipelineJSON(t, PipelineInput{Cells: []PipelineCell{{State: "active", Tenders: 2}}}, nil)
	none := pipelineJSON(t, PipelineInput{}, nil)

	assert.Equal(t, map[string]any{"suppressed": true}, below["capacity_used"])
	assert.Equal(t, map[string]any{"suppressed": true}, none["capacity_used"])
	assert.Equal(t, []any{}, none["groups"])
}

func TestPipelineCapacityIsSuppressedWhenAPartIsSuppressed(t *testing.T) {
	cases := map[string]PipelineInput{
		"the Active group is suppressed": {
			Cells: []PipelineCell{{State: "active", Tenders: 2}, {State: "on_hold", Tenders: 5}},
			Held:  []HeldFromCell{{State: "active", Tenders: 5}},
		},
		"the held-from-Active entry is hidden by a small sibling": {
			Cells: []PipelineCell{{State: "active", Tenders: 5}, {State: "on_hold", Tenders: 6}},
			Held:  []HeldFromCell{{State: "active", Tenders: 4}, {State: "assessing", Tenders: 2}},
		},
		"the On hold group is suppressed": {
			Cells: []PipelineCell{{State: "active", Tenders: 5}, {State: "on_hold", Tenders: 2}},
			Held:  []HeldFromCell{{State: "active", Tenders: 2}},
		},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, map[string]any{"suppressed": true}, pipelineJSON(t, in, nil)["capacity_used"])
		})
	}
}

func TestPipelineCapacityIsShownWhenAPartCountsNoTender(t *testing.T) {
	in := PipelineInput{Cells: []PipelineCell{{State: "on_hold", Tenders: 3}}, Held: []HeldFromCell{{State: "active", Tenders: 3}}}

	assert.Equal(t, map[string]any{"count": float64(3)}, pipelineJSON(t, in, nil)["capacity_used"])
}

func TestPipelineBaseTotalConvertsEachGroupAndSaysWhatItLeftOut(t *testing.T) {
	in := PipelineInput{Cells: []PipelineCell{
		{State: "active", Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "100")},
		{State: "active", Currency: str("EUR"), Tenders: 3, Valued: 3, Sum: rat(t, "10")},
		{State: "active", Currency: str("JPY"), Tenders: 3, Valued: 3, Sum: rat(t, "5")},
		{State: "active", Currency: str("CHF"), Tenders: 1, Valued: 1, Sum: rat(t, "5")},
		{State: "received", Currency: str("USD"), Tenders: 1, Valued: 1, Sum: rat(t, "5")},
	}}

	doc := pipelineJSON(t, in, NewConverter(rates()))

	assert.Equal(t, "USD", doc["base_currency"])
	assert.Equal(t, []any{map[string]any{"currency": "EUR", "rate": "1.10", "as_of": "2026-12-01"}}, doc["rates_used"])
	groups := groupsOf(t, doc)
	assert.Equal(t, map[string]any{"amount": "111.00", "unconverted_currencies": []any{"JPY"}, "excluded_suppressed": true}, groups[0]["base_total"])
	assert.NotContains(t, groups[1], "base_total", "a suppressed group has no figures")
}

func TestPipelineBaseTotalOfATenantWithNoBaseCurrencyIsNullOnEveryGroup(t *testing.T) {
	in := PipelineInput{Cells: []PipelineCell{{State: "active", Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "100")}}}

	doc := pipelineJSON(t, in, NewConverter(Rates{}))

	assert.Contains(t, doc, "base_currency")
	assert.Nil(t, doc["base_currency"])
	assert.Equal(t, []any{}, doc["rates_used"])
	groups := groupsOf(t, doc)
	assert.Contains(t, groups[0], "base_total")
	assert.Nil(t, groups[0]["base_total"])
}
