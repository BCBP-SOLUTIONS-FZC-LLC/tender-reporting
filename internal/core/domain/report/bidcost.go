package report

import (
	"math/big"
	"slices"
	"strings"
	"time"
)

// CostCell is the Tenders of one group with a bid cost in one currency. Tenders counts every Tender of the cell;
// HoursCount and AmountCount those that give hours and an amount, and Hours and Amount add them.
type CostCell struct {
	Key         Key
	Currency    *string
	Tenders     int64
	HoursCount  int64
	AmountCount int64
	Hours       *big.Rat
	Amount      *big.Rat
}

// CategoryCell is the amount of one bid cost category in one currency, summed over the Tenders of a group that name
// the category.
type CategoryCell struct {
	Key      Key
	Currency string
	Category string
	Tenders  int64
	Sum      *big.Rat
}

type BidCostInput struct {
	Cells      []CostCell
	Categories []CategoryCell
}

type CostEntry struct {
	Currency   string `json:"currency"`
	Total      string `json:"total,omitempty"`
	Average    string `json:"average,omitempty"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

type CategoryEntry struct {
	Category   string `json:"category"`
	Currency   string `json:"currency"`
	Total      string `json:"total,omitempty"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

type BidCostGroup struct {
	GroupKey
	Count        *int64              `json:"count,omitzero"`
	HoursTotal   string              `json:"hours_total,omitempty"`
	HoursAverage string              `json:"hours_average,omitempty"`
	Amounts      []CostEntry         `json:"amounts,omitzero"`
	Categories   []CategoryEntry     `json:"categories,omitzero"`
	BaseTotal    Optional[BaseTotal] `json:"base_total,omitzero"`
	Suppressed   bool                `json:"suppressed,omitempty"`
}

type BidCostReport struct {
	Meta
	BaseFields
	Groups []BidCostGroup `json:"groups"`
}

// BuildBidCost sums hours and amounts per group and averages them per Tender, and breaks each currency's amount down
// by category (LLD §2.5, A12). A currency entry below 3 Tenders is suppressed, and so is the whole category breakdown
// of a currency when its entry is or when any category of it is below 3, so no hidden entry can be found by subtraction.
func BuildBidCost(req Request, asOf time.Time, in BidCostInput, conv *Converter) BidCostReport {
	out := BidCostReport{Meta: req.meta(asOf), Groups: []BidCostGroup{}}
	for _, g := range groupByKey(in.Cells, func(c CostCell) Key { return c.Key }) {
		group := BidCostGroup{GroupKey: keyOf(req.By, g.key)}
		var tenders int64
		for _, c := range g.items {
			tenders += c.Tenders
		}
		if tenders < MinTenders {
			group.Suppressed = true
			out.Groups = append(out.Groups, group)
			continue
		}
		group.Count = &tenders
		hours, hoursCount := new(big.Rat), int64(0)
		for _, c := range g.items {
			if c.Hours != nil {
				hours.Add(hours, c.Hours)
			}
			hoursCount += c.HoursCount
		}
		if hoursCount == 0 || hoursCount >= MinTenders {
			group.HoursTotal, group.HoursAverage = money(hours), average(hours, hoursCount)
		}
		var suppressed map[string]bool
		var lines []Line
		group.Amounts, lines, suppressed = costEntries(g.items)
		ofGroup := slices.DeleteFunc(slices.Clone(in.Categories), func(c CategoryCell) bool { return compareKeys(c.Key, g.key) != 0 })
		group.Categories = categoryEntries(ofGroup, suppressed)
		group.BaseTotal = conv.GroupTotal(lines)
		out.Groups = append(out.Groups, group)
	}
	out.BaseFields = conv.Fields()
	return out
}

// costEntries makes the per-currency entries of a group, and names the currencies whose entry is suppressed.
func costEntries(cells []CostCell) ([]CostEntry, []Line, map[string]bool) {
	sorted := slices.Clone(cells)
	slices.SortFunc(sorted, func(a, b CostCell) int { return compareNullsLast(a.Currency, b.Currency) })
	entries, lines, suppressed := []CostEntry{}, []Line{}, map[string]bool{}
	for _, c := range sorted {
		if c.Currency == nil || c.AmountCount == 0 {
			continue
		}
		if c.AmountCount < MinTenders {
			entries = append(entries, CostEntry{Currency: *c.Currency, Suppressed: true})
			lines = append(lines, Line{Currency: *c.Currency, Suppressed: true})
			suppressed[*c.Currency] = true
			continue
		}
		entries = append(entries, CostEntry{Currency: *c.Currency, Total: money(c.Amount), Average: average(c.Amount, c.AmountCount)})
		lines = append(lines, Line{Currency: *c.Currency, Amount: c.Amount})
	}
	return entries, lines, suppressed
}

// categoryEntries lists each category's amount per currency, ordered by category then currency. Within a currency
// every entry is suppressed when the currency entry is or when any category counts below 3 Tenders.
func categoryEntries(cells []CategoryCell, suppressedCurrency map[string]bool) []CategoryEntry {
	hide := map[string]bool{}
	for _, c := range cells {
		if suppressedCurrency[c.Currency] || c.Tenders < MinTenders {
			hide[c.Currency] = true
		}
	}
	sorted := slices.Clone(cells)
	slices.SortFunc(sorted, func(a, b CategoryCell) int {
		if c := strings.Compare(a.Category, b.Category); c != 0 {
			return c
		}
		return strings.Compare(a.Currency, b.Currency)
	})
	out := make([]CategoryEntry, 0, len(sorted))
	for _, c := range sorted {
		if hide[c.Currency] {
			out = append(out, CategoryEntry{Category: c.Category, Currency: c.Currency, Suppressed: true})
			continue
		}
		out = append(out, CategoryEntry{Category: c.Category, Currency: c.Currency, Total: money(c.Sum)})
	}
	return out
}
