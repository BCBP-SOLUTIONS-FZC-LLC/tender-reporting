package report

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rat(t *testing.T, s string) *big.Rat {
	t.Helper()
	r, err := ParseAmount(s)
	require.NoError(t, err)
	return r
}

func TestParseAmountReadsADecimalAndRefusesAnythingElse(t *testing.T) {
	r, err := ParseAmount("1234.50")
	require.NoError(t, err)
	assert.Equal(t, "1234.50", money(r))

	for _, bad := range []string{"", "abc", "1,5"} {
		_, err := ParseAmount(bad)
		assert.Error(t, err, bad)
	}
}

func TestMoneyRoundsHalfEvenToTwoPlaces(t *testing.T) {
	cases := map[string]string{
		"0":          "0.00",
		"1":          "1.00",
		"1.005":      "1.00",
		"1.015":      "1.02",
		"1.025":      "1.02",
		"2.675":      "2.68",
		"0.125":      "0.12",
		"0.135":      "0.14",
		"-1.005":     "-1.00",
		"-1.015":     "-1.02",
		"-0.004":     "0.00",
		"-0.5":       "-0.50",
		"1.00499999": "1.00",
		"1.00500001": "1.01",
		"-12.345":    "-12.34",
		"-12.355":    "-12.36",
	}
	for in, want := range cases {
		assert.Equal(t, want, money(rat(t, in)), in)
	}
}

func TestAverageDividesTheSumByTheCountAndRoundsHalfEven(t *testing.T) {
	assert.Equal(t, "3.33", average(rat(t, "10"), 3))
	assert.Equal(t, "2.50", average(rat(t, "5"), 2))
	assert.Equal(t, "0.12", average(rat(t, "0.25"), 2), "0.125 rounds to the even 0.12")
	assert.Equal(t, "0.00", average(rat(t, "5"), 0), "no Tender has the figure")
}

func TestRateRoundsToFourPlacesHalfEven(t *testing.T) {
	assert.InDelta(t, 0.6667, rate(2, 1), 0)
	assert.InDelta(t, 0.5, rate(1, 1), 0)
	assert.InDelta(t, 0.1250, rate(1, 7), 0, "1/8 is 0.125")
	assert.InDelta(t, 0.3333, rate(1, 2), 0)
}

func TestRateOfNoWonAndNoLostIsNull(t *testing.T) {
	assert.False(t, rateOf(0, 0).Value != nil)
	assert.True(t, rateOf(0, 0).Set)
	require.NotNil(t, rateOf(3, 1).Value)
	assert.InDelta(t, 0.75, *rateOf(3, 1).Value, 0)
}

func TestMoneyEntriesAreOrderedByCurrencySuppressBelowThreeAndSkipCellsWithNoValue(t *testing.T) {
	cells := []valueCell{
		{currency: str("USD"), valued: 3, sum: rat(t, "30")},
		{currency: str("EUR"), valued: 2, sum: rat(t, "20")},
		{currency: nil, valued: 4, sum: rat(t, "40")},
		{currency: str("AED"), valued: 0},
	}

	entries, lines := moneyEntries(cells)

	assert.Equal(t, []Money{{Currency: "EUR", Suppressed: true}, {Currency: "USD", Amount: "30.00"}}, entries)
	require.Len(t, lines, 2)
	assert.True(t, lines[0].Suppressed)
	assert.Equal(t, "USD", lines[1].Currency)
}

func TestMedianOfAnEvenCountIsTheMeanOfTheMiddleTwoRoundedHalfEven(t *testing.T) {
	assert.Equal(t, "20.00", median([]*big.Rat{rat(t, "30"), rat(t, "10"), rat(t, "20")}))
	assert.Equal(t, "15.00", median([]*big.Rat{rat(t, "10"), rat(t, "20")}))
	assert.Equal(t, "0.12", median([]*big.Rat{rat(t, "0.12"), rat(t, "0.13")}), "0.125 rounds to the even 0.12")
	assert.Equal(t, "7.00", median([]*big.Rat{rat(t, "7")}))
}
