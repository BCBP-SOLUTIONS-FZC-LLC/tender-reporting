package report

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func awardedDoc(t *testing.T, by string, cells []ValueCell, conv *Converter) map[string]any {
	t.Helper()
	return buildJSON(t, BuildAwardedValue(Request{Report: AwardedValue, By: by, BaseTotal: conv != nil}, asOf, cells, conv))
}

func TestAwardedValueSumsThePerCurrencyOfEachGroupAndSuppressesBelowThree(t *testing.T) {
	energy, rail := "energy", "rail"
	cells := []ValueCell{
		{Key: Key{Sector: &rail}, Currency: str("USD"), Tenders: 2, Valued: 2, Sum: rat(t, "20")},
		{Key: Key{Sector: &energy}, Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "5000.125")},
		{Key: Key{Sector: &energy}, Currency: str("EUR"), Tenders: 2, Valued: 1, Sum: rat(t, "10")},
		{Key: Key{Sector: &energy}, Tenders: 1},
	}

	doc := awardedDoc(t, BySector, cells, nil)

	groups := groupsOf(t, doc)
	require.Len(t, groups, 2)
	assert.Equal(t, "energy", groups[0]["sector"])
	assert.EqualValues(t, 6, groups[0]["count"])
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "suppressed": true},
		map[string]any{"currency": "USD", "amount": "5000.12"},
	}, groups[0]["values"])
	assert.Equal(t, map[string]any{"sector": "rail", "suppressed": true}, groups[1])
	assert.NotContains(t, doc, "base_currency")
}

func TestAwardedValueBaseTotalConvertsEachGroup(t *testing.T) {
	cells := []ValueCell{
		{Currency: str("USD"), Tenders: 3, Valued: 3, Sum: rat(t, "100")},
		{Currency: str("EUR"), Tenders: 3, Valued: 3, Sum: rat(t, "10")},
	}

	doc := awardedDoc(t, ByAll, cells, NewConverter(rates()))

	assert.Equal(t, "USD", doc["base_currency"])
	groups := groupsOf(t, doc)
	assert.Equal(t, map[string]any{"amount": "111.00", "unconverted_currencies": []any{}, "excluded_suppressed": false}, groups[0]["base_total"])
	assert.Equal(t, []any{map[string]any{"currency": "EUR", "rate": "1.10", "as_of": "2026-12-01"}}, doc["rates_used"])
}

func TestAwardedValueOfNothingAnswersNoGroups(t *testing.T) {
	assert.Equal(t, []any{}, awardedDoc(t, ByAll, nil, nil)["groups"])
}
