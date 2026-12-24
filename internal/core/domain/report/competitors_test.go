package report

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	o1 = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	o2 = uuid.MustParse("0198c0a2-0000-7000-8000-000000000002")
	o3 = uuid.MustParse("0198c0a2-0000-7000-8000-000000000003")
	o4 = uuid.MustParse("0198c0a2-0000-7000-8000-000000000004")
)

func closed(d int) time.Time { return time.Date(2026, 6, d, 0, 0, 0, 0, time.UTC) }

func competitorsDoc(t *testing.T, rows []CompetitorRow) map[string]any {
	t.Helper()
	return buildJSON(t, BuildCompetitors(Request{Report: Competitors}, asOf, rows))
}

func TestCompetitorsMergeNamesTrimmedAndIgnoringCaseAndShowTheMostRecentSpelling(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o1, ClosedOn: closed(1), Name: "  acme corp ", Price: rat(t, "10"), Currency: str("USD")},
		{OutcomeID: o2, ClosedOn: closed(3), Name: "ACME Corp", Price: rat(t, "20"), Currency: str("USD")},
		{OutcomeID: o3, ClosedOn: closed(2), Name: "Acme corp", Price: rat(t, "30"), Currency: str("USD")},
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	require.Len(t, groups, 1)
	assert.Equal(t, "ACME Corp", groups[0]["name"], "the spelling of the most recent outcome")
	assert.EqualValues(t, 3, groups[0]["appearances"])
}

func TestCompetitorsOfOneClosingDateShowTheSpellingOfTheLaterOutcomeIdInAnyRowOrder(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o2, ClosedOn: closed(1), Name: "ACME"},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "AcMe"},
		{OutcomeID: o1, ClosedOn: closed(1), Name: "acme"},
	}
	reversed := []CompetitorRow{rows[2], rows[1], rows[0]}

	for _, in := range [][]CompetitorRow{rows, reversed} {
		assert.Equal(t, "AcMe", groupsOf(t, competitorsDoc(t, in))[0]["name"])
	}
}

func TestCompetitorsGiveTheLowestHighestAndMedianPricePerCurrency(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "10"), Currency: str("USD")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "40"), Currency: str("USD")},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "20"), Currency: str("USD")},
		{OutcomeID: o4, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "30"), Currency: str("USD")},
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "5"), Currency: str("EUR")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "6"), Currency: str("EUR")},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "7"), Currency: str("EUR")},
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	assert.EqualValues(t, 4, groups[0]["appearances"])
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "lowest": "5.00", "highest": "7.00", "median": "6.00"},
		map[string]any{"currency": "USD", "lowest": "10.00", "highest": "40.00", "median": "25.00"},
	}, groups[0]["prices"])
}

func TestCompetitorsSuppressACurrencyBelowThreeTendersAndAGroupBelowThree(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "1"), Currency: str("USD")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "2"), Currency: str("USD")},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "3"), Currency: str("USD")},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "9"), Currency: str("EUR")},
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Bolt", Price: rat(t, "1"), Currency: str("USD")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Bolt"},
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	require.Len(t, groups, 2)
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "suppressed": true},
		map[string]any{"currency": "USD", "lowest": "1.00", "highest": "3.00", "median": "2.00"},
	}, groups[0]["prices"])
	assert.Equal(t, map[string]any{"name": "Bolt", "suppressed": true}, groups[1])
}

func TestCompetitorsCountAnOutcomeOnceEvenWhenItNamesTheCompetitorTwice(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "1"), Currency: str("USD")},
		{OutcomeID: o1, ClosedOn: closed(1), Name: "acme", Price: rat(t, "2"), Currency: str("USD")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "3"), Currency: str("USD")},
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	assert.Equal(t, map[string]any{"name": "Acme", "suppressed": true}, groups[0], "two outcomes, so below three")
}

func TestCompetitorsWithAPriceAndNoCurrencyAtAllHaveNoPriceEntryAndABlankNameIsLeftOut(t *testing.T) {
	rows := []CompetitorRow{
		{OutcomeID: o1, ClosedOn: closed(1), Name: "Acme", Price: rat(t, "1")},
		{OutcomeID: o2, ClosedOn: closed(1), Name: "Acme"},
		{OutcomeID: o3, ClosedOn: closed(1), Name: "Acme"},
		{OutcomeID: o1, ClosedOn: closed(1), Name: "   ", Price: rat(t, "9"), Currency: str("USD")},
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	require.Len(t, groups, 1)
	assert.Equal(t, []any{}, groups[0]["prices"])
	assert.EqualValues(t, 3, groups[0]["appearances"])
}

func TestCompetitorsAreOrderedByTheNameIgnoringCase(t *testing.T) {
	rows := make([]CompetitorRow, 0, 9)
	for _, name := range []string{"bolt", "Acme", "Zed"} {
		for _, o := range []uuid.UUID{o1, o2, o3} {
			rows = append(rows, CompetitorRow{OutcomeID: o, ClosedOn: closed(1), Name: name})
		}
	}

	groups := groupsOf(t, competitorsDoc(t, rows))

	require.Len(t, groups, 3)
	assert.Equal(t, []string{"Acme", "bolt", "Zed"}, []string{groups[0]["name"].(string), groups[1]["name"].(string), groups[2]["name"].(string)})
}

func TestCompetitorsOfNothingAnswerNoGroups(t *testing.T) {
	assert.Equal(t, []any{}, competitorsDoc(t, nil)["groups"])
}
