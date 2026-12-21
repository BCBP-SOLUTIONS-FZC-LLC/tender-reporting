package report

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func str(s string) *string { return &s }

func rates() Rates {
	return Rates{BaseCurrency: str("USD"), Entries: []Rate{
		{Currency: "EUR", Rate: "1.10", AsOf: "2026-12-01"},
		{Currency: "AED", Rate: "0.2723", AsOf: "2026-11-30"},
	}}
}

func TestTotalConvertsEachCurrencyAtItsRateAndTakesTheBaseCurrencyAsItIs(t *testing.T) {
	c := NewConverter(rates())

	total := c.Total([]Line{
		{Currency: "USD", Amount: rat(t, "100.00")},
		{Currency: "EUR", Amount: rat(t, "10.00")},
		{Currency: "AED", Amount: rat(t, "100.00")},
	})

	require.NotNil(t, total)
	assert.Equal(t, "138.23", total.Amount, "100 + 11.00 + 27.23")
	assert.Empty(t, total.UnconvertedCurrencies)
	assert.False(t, total.ExcludedSuppressed)
}

func TestTotalRoundsOnceAfterTheSum(t *testing.T) {
	c := NewConverter(Rates{BaseCurrency: str("USD"), Entries: []Rate{{Currency: "EUR", Rate: "0.333", AsOf: "2026-12-01"}}})

	// Each conversion is 0.33300 and 0.33300; rounded one by one they would sum to 0.66, the sum 0.666 rounds to 0.67.
	total := c.Total([]Line{{Currency: "EUR", Amount: rat(t, "1.00")}, {Currency: "EUR", Amount: rat(t, "1.00")}})

	assert.Equal(t, "0.67", total.Amount)
}

func TestTotalNamesTheCurrenciesWithNoRateAndLeavesThemOut(t *testing.T) {
	c := NewConverter(rates())

	total := c.Total([]Line{
		{Currency: "USD", Amount: rat(t, "5.00")},
		{Currency: "JPY", Amount: rat(t, "900.00")},
		{Currency: "CHF", Amount: rat(t, "1.00")},
		{Currency: "JPY", Amount: rat(t, "1.00")},
	})

	assert.Equal(t, "5.00", total.Amount)
	assert.Equal(t, []string{"CHF", "JPY"}, total.UnconvertedCurrencies)
}

func TestTotalSaysWhenASuppressedEntryWasLeftOut(t *testing.T) {
	c := NewConverter(rates())

	total := c.Total([]Line{
		{Currency: "USD", Amount: rat(t, "5.00")},
		{Currency: "EUR", Suppressed: true},
		{Currency: "JPY", Suppressed: true},
	})

	assert.Equal(t, "5.00", total.Amount)
	assert.True(t, total.ExcludedSuppressed)
	assert.Empty(t, total.UnconvertedCurrencies, "a suppressed entry's currency is not named")
}

func TestTotalOfNothingIsZero(t *testing.T) {
	total := NewConverter(rates()).Total(nil)

	assert.Equal(t, "0.00", total.Amount)
	assert.NotNil(t, total.UnconvertedCurrencies)
}

func TestTheConverterReportsEveryRateUsedOnceOrderedByCurrency(t *testing.T) {
	c := NewConverter(rates())
	c.Total([]Line{{Currency: "EUR", Amount: rat(t, "1.00")}, {Currency: "USD", Amount: rat(t, "1.00")}})
	c.Total([]Line{{Currency: "AED", Amount: rat(t, "1.00")}, {Currency: "EUR", Amount: rat(t, "2.00")}, {Currency: "JPY", Amount: rat(t, "2.00")}})

	assert.Equal(t, []RateUsed{
		{Currency: "AED", Rate: "0.2723", AsOf: "2026-11-30"},
		{Currency: "EUR", Rate: "1.10", AsOf: "2026-12-01"},
	}, c.Used())
}

func TestATenantWithNoBaseCurrencyTotalsNothing(t *testing.T) {
	c := NewConverter(Rates{})

	assert.Nil(t, c.BaseCurrency())
	assert.Nil(t, c.Total([]Line{{Currency: "USD", Amount: rat(t, "1.00")}}))
	assert.Equal(t, []RateUsed{}, c.Used())
}

func TestARateThatIsNotADecimalIsTreatedAsMissing(t *testing.T) {
	c := NewConverter(Rates{BaseCurrency: str("USD"), Entries: []Rate{{Currency: "EUR", Rate: "n/a", AsOf: "2026-12-01"}}})

	total := c.Total([]Line{{Currency: "EUR", Amount: rat(t, "1.00")}})

	assert.Equal(t, []string{"EUR"}, total.UnconvertedCurrencies)
}

func TestBaseFieldsMarshalAsTheSpecShowsThem(t *testing.T) {
	type doc struct {
		BaseFields
	}
	c := NewConverter(rates())
	c.Total([]Line{{Currency: "EUR", Amount: rat(t, "1.00")}})

	raw, err := json.Marshal(doc{c.Fields()})
	require.NoError(t, err)
	assert.JSONEq(t, `{"base_currency":"USD","rates_used":[{"currency":"EUR","rate":"1.10","as_of":"2026-12-01"}]}`, string(raw))

	raw, err = json.Marshal(doc{NewConverter(Rates{}).Fields()})
	require.NoError(t, err)
	assert.JSONEq(t, `{"base_currency":null,"rates_used":[]}`, string(raw))

	raw, err = json.Marshal(doc{(*Converter)(nil).Fields()})
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(raw), "no base total asked for")
}

func TestBaseTotalOfAGroupIsNullWithNoBaseCurrencyAndAbsentWhenNotAsked(t *testing.T) {
	asked := NewConverter(Rates{})
	var notAsked *Converter

	assert.Equal(t, Optional[BaseTotal]{Set: true}, asked.GroupTotal(nil))
	assert.Equal(t, Optional[BaseTotal]{}, notAsked.GroupTotal(nil))
	got := NewConverter(rates()).GroupTotal([]Line{{Currency: "USD", Amount: rat(t, "2")}})
	require.True(t, got.Set)
	assert.Equal(t, "2.00", got.Value.Amount)
}
