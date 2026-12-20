package report

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

var errAmount = errors.New("not a decimal amount")

// Money is a sum in one currency; a suppressed entry names the currency and no figure (LLD §2.5).
type Money struct {
	Currency   string `json:"currency"`
	Amount     string `json:"amount,omitempty"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

// valueCell is the part of a row the per-currency entries of a group read: the Tenders that carry a value in the
// currency, and their sum.
type valueCell struct {
	currency *string
	valued   int64
	sum      *big.Rat
}

// moneyEntries makes a group's currency entries, ordered by currency, with the lines a base total converts. A cell with
// no currency or no value has no entry; an entry that counts fewer than 3 Tenders is suppressed.
func moneyEntries(cells []valueCell) ([]Money, []Line) {
	sorted := slices.Clone(cells)
	slices.SortFunc(sorted, func(a, b valueCell) int { return compareNullsLast(a.currency, b.currency) })
	entries, lines := []Money{}, []Line{}
	for _, c := range sorted {
		if c.currency == nil || c.valued == 0 {
			continue
		}
		if c.valued < MinTenders {
			entries = append(entries, Money{Currency: *c.currency, Suppressed: true})
			lines = append(lines, Line{Currency: *c.currency, Suppressed: true})
			continue
		}
		entries = append(entries, Money{Currency: *c.currency, Amount: money(c.sum)})
		lines = append(lines, Line{Currency: *c.currency, Amount: c.sum})
	}
	return entries, lines
}

// ParseAmount reads a decimal the database gives as text. Money is carried as exact fractions and rounded once, at
// the figure the answer shows (LLD §4.4).
func ParseAmount(s string) (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("%w: %q", errAmount, s)
	}
	return r, nil
}

// scaled is r times 10^places rounded half-even to an integer.
func scaled(r *big.Rat, places int) *big.Int {
	factor := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
	num := new(big.Int).Mul(r.Num(), factor)
	q, rem := new(big.Int).QuoRem(num, r.Denom(), new(big.Int))
	twice := new(big.Int).Mul(new(big.Int).Abs(rem), big.NewInt(2))
	if c := twice.Cmp(r.Denom()); c > 0 || (c == 0 && q.Bit(0) == 1) {
		if num.Sign() < 0 {
			q.Sub(q, big.NewInt(1))
		} else {
			q.Add(q, big.NewInt(1))
		}
	}
	return q
}

// money is r as a decimal string with two places, rounded half-even.
func money(r *big.Rat) string {
	q := scaled(r, 2)
	sign := ""
	if q.Sign() < 0 {
		sign = "-"
		q.Neg(q)
	}
	digits := q.String()
	if len(digits) < 3 {
		digits = strings.Repeat("0", 3-len(digits)) + digits
	}
	return sign + digits[:len(digits)-2] + "." + digits[len(digits)-2:]
}

// average is sum over n as money; no Tender gives 0.00.
func average(sum *big.Rat, n int64) string {
	if n == 0 {
		return money(new(big.Rat))
	}
	return money(new(big.Rat).Quo(sum, new(big.Rat).SetInt64(n)))
}

// rate is won over won plus lost, rounded half-even to four places.
func rate(won, lost int64) float64 {
	r := new(big.Rat).SetFrac64(won, won+lost)
	q, _ := new(big.Float).SetInt(scaled(r, 4)).Float64()
	return q / 10000
}

// rateOf is the rate field: null when no Tender was won or lost.
func rateOf(won, lost int64) Optional[float64] {
	if won+lost == 0 {
		return some[float64](nil)
	}
	v := rate(won, lost)
	return some(&v)
}

// median is the middle value, or the mean of the middle two, as money.
func median(values []*big.Rat) string {
	sorted := slices.Clone(values)
	slices.SortFunc(sorted, func(a, b *big.Rat) int { return a.Cmp(b) })
	n := len(sorted)
	if n%2 == 1 {
		return money(sorted[n/2])
	}
	mid := new(big.Rat).Add(sorted[n/2-1], sorted[n/2])
	return money(mid.Quo(mid, big.NewRat(2, 1)))
}
