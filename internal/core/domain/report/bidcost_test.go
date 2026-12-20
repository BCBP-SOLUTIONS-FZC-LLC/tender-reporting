package report

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func bidCostDoc(t *testing.T, in BidCostInput, conv *Converter) map[string]any {
	t.Helper()
	return buildJSON(t, BuildBidCost(Request{Report: BidCost, By: ByAll, BaseTotal: conv != nil}, asOf, in, conv))
}

func TestBidCostSumsHoursAndAmountsAndAveragesThemPerTender(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{
		{Currency: str("USD"), Tenders: 4, HoursCount: 4, AmountCount: 4, Hours: rat(t, "10.00"), Amount: rat(t, "1000.00")},
		{Currency: str("EUR"), Tenders: 3, HoursCount: 2, AmountCount: 3, Hours: rat(t, "5.00"), Amount: rat(t, "100.01")},
	}}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	require.Len(t, groups, 1)
	assert.EqualValues(t, 7, groups[0]["count"])
	assert.Equal(t, "15.00", groups[0]["hours_total"])
	assert.Equal(t, "2.50", groups[0]["hours_average"], "15 hours over the 6 Tenders that gave hours")
	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "total": "100.01", "average": "33.34"},
		map[string]any{"currency": "USD", "total": "1000.00", "average": "250.00"},
	}, groups[0]["amounts"])
}

func TestBidCostSuppressesACurrencyEntryBelowThreeTenders(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{
		{Currency: str("USD"), Tenders: 3, HoursCount: 3, AmountCount: 3, Hours: rat(t, "3"), Amount: rat(t, "30")},
		{Currency: str("EUR"), Tenders: 2, HoursCount: 2, AmountCount: 2, Hours: rat(t, "2"), Amount: rat(t, "20")},
	}}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, []any{
		map[string]any{"currency": "EUR", "suppressed": true},
		map[string]any{"currency": "USD", "total": "30.00", "average": "10.00"},
	}, groups[0]["amounts"])
}

func TestBidCostSuppressesAGroupBelowThreeTenders(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{{Tenders: 2, HoursCount: 2, Hours: rat(t, "4")}}}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, map[string]any{"suppressed": true}, groups[0])
}

func TestBidCostCategoriesAreOrderedByCategoryThenCurrency(t *testing.T) {
	in := BidCostInput{
		Cells: []CostCell{
			{Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "300")},
			{Currency: str("EUR"), Tenders: 3, AmountCount: 3, Amount: rat(t, "30")},
		},
		Categories: []CategoryCell{
			{Currency: "USD", Category: "travel", Tenders: 3, Sum: rat(t, "100")},
			{Currency: "EUR", Category: "travel", Tenders: 3, Sum: rat(t, "10.5")},
			{Currency: "USD", Category: "labour", Tenders: 4, Sum: rat(t, "200")},
		},
	}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, []any{
		map[string]any{"category": "labour", "currency": "USD", "total": "200.00"},
		map[string]any{"category": "travel", "currency": "EUR", "total": "10.50"},
		map[string]any{"category": "travel", "currency": "USD", "total": "100.00"},
	}, groups[0]["categories"])
}

func TestBidCostSuppressesEveryCategoryOfACurrencyWhenOneCountsBelowThree(t *testing.T) {
	in := BidCostInput{
		Cells: []CostCell{
			{Currency: str("USD"), Tenders: 5, AmountCount: 5, Amount: rat(t, "500")},
			{Currency: str("EUR"), Tenders: 5, AmountCount: 5, Amount: rat(t, "50")},
		},
		Categories: []CategoryCell{
			{Currency: "USD", Category: "labour", Tenders: 5, Sum: rat(t, "400")},
			{Currency: "USD", Category: "travel", Tenders: 2, Sum: rat(t, "100")},
			{Currency: "EUR", Category: "labour", Tenders: 5, Sum: rat(t, "50")},
		},
	}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, []any{
		map[string]any{"category": "labour", "currency": "EUR", "total": "50.00"},
		map[string]any{"category": "labour", "currency": "USD", "suppressed": true},
		map[string]any{"category": "travel", "currency": "USD", "suppressed": true},
	}, groups[0]["categories"], "the EUR breakdown is untouched; the USD breakdown is hidden whole")
}

func TestBidCostSuppressesTheCategoriesOfASuppressedCurrencyEntry(t *testing.T) {
	in := BidCostInput{
		Cells: []CostCell{
			{Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "300")},
			{Currency: str("EUR"), Tenders: 2, AmountCount: 2, Amount: rat(t, "20")},
		},
		Categories: []CategoryCell{
			{Currency: "EUR", Category: "labour", Tenders: 2, Sum: rat(t, "20")},
			{Currency: "USD", Category: "labour", Tenders: 3, Sum: rat(t, "300")},
		},
	}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, []any{
		map[string]any{"category": "labour", "currency": "EUR", "suppressed": true},
		map[string]any{"category": "labour", "currency": "USD", "total": "300.00"},
	}, groups[0]["categories"])
}

func TestBidCostKeepsEachGroupsCategoriesWithItsOwnGroup(t *testing.T) {
	a, b, bAgain := "a", "b", "b" // the store gives each row its own pointers
	in := BidCostInput{
		Cells: []CostCell{
			{Key: Key{Region: &a}, Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "3")},
			{Key: Key{Region: &b}, Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "6")},
		},
		Categories: []CategoryCell{
			{Key: Key{Region: &bAgain}, Currency: "USD", Category: "labour", Tenders: 3, Sum: rat(t, "6")},
		},
	}

	groups := groupsOf(t, buildJSON(t, BuildBidCost(Request{Report: BidCost, By: ByRegion}, asOf, in, nil)))

	require.Len(t, groups, 2)
	assert.Equal(t, []any{}, groups[0]["categories"])
	assert.Len(t, groups[1]["categories"], 1)
}

func TestBidCostBaseTotalConvertsTheAmountsOfEachGroup(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{
		{Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "100")},
		{Currency: str("EUR"), Tenders: 3, AmountCount: 3, Amount: rat(t, "10")},
		{Currency: str("JPY"), Tenders: 3, AmountCount: 3, Amount: rat(t, "10")},
	}}

	doc := bidCostDoc(t, in, NewConverter(rates()))

	assert.Equal(t, map[string]any{"amount": "111.00", "unconverted_currencies": []any{"JPY"}, "excluded_suppressed": false}, groupsOf(t, doc)[0]["base_total"])
	assert.Equal(t, "USD", doc["base_currency"])
}

func TestBidCostLeavesOutHoursWhenOnlyOneOrTwoTendersGiveThem(t *testing.T) {
	for _, given := range []int64{1, 2} {
		in := BidCostInput{Cells: []CostCell{{Currency: str("USD"), Tenders: 5, HoursCount: given, AmountCount: 5, Hours: rat(t, "4"), Amount: rat(t, "9")}}}

		groups := groupsOf(t, bidCostDoc(t, in, nil))

		assert.NotContains(t, groups[0], "hours_total", "given by %d", given)
		assert.NotContains(t, groups[0], "hours_average", "given by %d", given)
	}
}

func TestBidCostShowsHoursWhenThreeTendersGiveThem(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{{Currency: str("USD"), Tenders: 5, HoursCount: 3, AmountCount: 5, Hours: rat(t, "6"), Amount: rat(t, "9")}}}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, "6.00", groups[0]["hours_total"])
	assert.Equal(t, "2.00", groups[0]["hours_average"])
}

func TestBidCostOfAGroupWithNoHoursShowsZeroHours(t *testing.T) {
	in := BidCostInput{Cells: []CostCell{{Currency: str("USD"), Tenders: 3, AmountCount: 3, Amount: rat(t, "9")}}}

	groups := groupsOf(t, bidCostDoc(t, in, nil))

	assert.Equal(t, "0.00", groups[0]["hours_total"])
	assert.Equal(t, "0.00", groups[0]["hours_average"])
}
