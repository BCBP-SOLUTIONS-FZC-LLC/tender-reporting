package report

import (
	"math/big"
	"slices"
	"strings"
)

// Rate is one currency's rate in the tenant's exchange rates: the base-currency value of one unit (LLD §3.8).
type Rate struct {
	Currency string
	Rate     string
	AsOf     string
}

// Rates are the tenant's base currency and exchange rates of the current generation. A tenant with no row, or no base
// currency, has a nil BaseCurrency.
type Rates struct {
	BaseCurrency *string
	Entries      []Rate
}

// RateUsed is a rate a base-currency total used (LLD §4.4).
type RateUsed struct {
	Currency string `json:"currency"`
	Rate     string `json:"rate"`
	AsOf     string `json:"as_of"`
}

// BaseTotal is a group's money figures converted into the base currency (LLD §2.5 item 5).
type BaseTotal struct {
	Amount                string   `json:"amount"`
	UnconvertedCurrencies []string `json:"unconverted_currencies"`
	ExcludedSuppressed    bool     `json:"excluded_suppressed"`
}

// BaseFields are the answer fields a base-currency total adds: left out when the total was not asked for.
type BaseFields struct {
	BaseCurrency Optional[string] `json:"base_currency,omitzero"`
	RatesUsed    []RateUsed       `json:"rates_used,omitzero"`
}

// Line is one currency entry of a group: a sum, or a suppressed entry with none.
type Line struct {
	Currency   string
	Amount     *big.Rat
	Suppressed bool
}

type parsedRate struct {
	value *big.Rat
	entry Rate
}

// Converter totals the money figures of the groups of one answer at the tenant's exchange rates and remembers the rates
// it used. A nil Converter is a base total that was not asked for.
type Converter struct {
	base  *string
	rates map[string]parsedRate
	used  map[string]RateUsed
}

// NewConverter is the converter of one answer. A rate that is not a decimal counts as missing.
func NewConverter(r Rates) *Converter {
	c := &Converter{base: r.BaseCurrency, rates: map[string]parsedRate{}, used: map[string]RateUsed{}}
	for _, e := range r.Entries {
		if v, err := ParseAmount(e.Rate); err == nil {
			c.rates[e.Currency] = parsedRate{value: v, entry: e}
		}
	}
	return c
}

// BaseCurrency is the tenant's base currency, nil when it has none.
func (c *Converter) BaseCurrency() *string { return c.base }

// Total converts the non-suppressed lines at their rates, takes an amount in the base currency as it is, sums them and
// rounds half-even once, after the sum. It is nil when the tenant has no base currency.
func (c *Converter) Total(lines []Line) *BaseTotal {
	if c.base == nil {
		return nil
	}
	sum := new(big.Rat)
	out := &BaseTotal{UnconvertedCurrencies: []string{}}
	for _, l := range lines {
		switch r, ok := c.rates[l.Currency]; {
		case l.Suppressed:
			out.ExcludedSuppressed = true
		case l.Currency == *c.base:
			sum.Add(sum, l.Amount)
		case !ok:
			if !slices.Contains(out.UnconvertedCurrencies, l.Currency) {
				out.UnconvertedCurrencies = append(out.UnconvertedCurrencies, l.Currency)
			}
		default:
			sum.Add(sum, new(big.Rat).Mul(l.Amount, r.value))
			c.used[l.Currency] = RateUsed{Currency: l.Currency, Rate: r.entry.Rate, AsOf: r.entry.AsOf}
		}
	}
	slices.Sort(out.UnconvertedCurrencies)
	out.Amount = money(sum)
	return out
}

// GroupTotal is the group's base_total field: absent when not asked for, null when the tenant has no base currency.
func (c *Converter) GroupTotal(lines []Line) Optional[BaseTotal] {
	if c == nil {
		return Optional[BaseTotal]{}
	}
	return some(c.Total(lines))
}

// Used lists the rates the totals used, ordered by currency.
func (c *Converter) Used() []RateUsed {
	out := make([]RateUsed, 0, len(c.used))
	for _, u := range c.used {
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b RateUsed) int { return strings.Compare(a.Currency, b.Currency) })
	return out
}

// Fields are the base_currency and rates_used the answer carries.
func (c *Converter) Fields() BaseFields {
	if c == nil {
		return BaseFields{}
	}
	return BaseFields{BaseCurrency: some(c.base), RatesUsed: c.Used()}
}
