package report

import (
	"math/big"
	"time"
)

// ValueCell is the Tenders of one group and one currency of awarded value. Currency is nil for an outcome with no
// currency; Valued counts the Tenders that carry a value, and Sum adds those values.
type ValueCell struct {
	Key      Key
	Currency *string
	Tenders  int64
	Valued   int64
	Sum      *big.Rat
}

type AwardedValueGroup struct {
	GroupKey
	Count      *int64              `json:"count,omitzero"`
	Values     []Money             `json:"values,omitzero"`
	BaseTotal  Optional[BaseTotal] `json:"base_total,omitzero"`
	Suppressed bool                `json:"suppressed,omitempty"`
}

type AwardedValueReport struct {
	Meta
	BaseFields
	Groups []AwardedValueGroup `json:"groups"`
}

// BuildAwardedValue counts the won Tenders of each group and sums their awarded value per currency (LLD §2.5).
func BuildAwardedValue(req Request, asOf time.Time, cells []ValueCell, conv *Converter) AwardedValueReport {
	out := AwardedValueReport{Meta: req.meta(asOf), Groups: []AwardedValueGroup{}}
	for _, g := range groupByKey(cells, func(c ValueCell) Key { return c.Key }) {
		var tenders int64
		values := make([]valueCell, 0, len(g.items))
		for _, c := range g.items {
			tenders += c.Tenders
			values = append(values, valueCell{currency: c.Currency, valued: c.Valued, sum: c.Sum})
		}
		group := AwardedValueGroup{GroupKey: keyOf(req.By, g.key)}
		if tenders < MinTenders {
			group.Suppressed = true
		} else {
			var lines []Line
			group.Count = &tenders
			group.Values, lines = moneyEntries(values)
			group.BaseTotal = conv.GroupTotal(lines)
		}
		out.Groups = append(out.Groups, group)
	}
	out.BaseFields = conv.Fields()
	return out
}
