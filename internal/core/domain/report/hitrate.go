package report

import "time"

// HitRateRow counts the Tenders of one group by what became of them (LLD §2.5): every Tender submitted in the period,
// and those won, lost (a withdrawal by the company included), withdrawn by the counterparty, lapsed, and still awaiting
// an outcome.
type HitRateRow struct {
	Key                                                             Key
	Submitted, Won, Lost, WithdrawnByCounterparty, Lapsed, Awaiting int64
}

type HitRateGroup struct {
	GroupKey
	Submitted               *int64            `json:"submitted,omitzero"`
	Won                     *int64            `json:"won,omitzero"`
	Lost                    *int64            `json:"lost,omitzero"`
	WithdrawnByCounterparty *int64            `json:"withdrawn_by_counterparty,omitzero"`
	Lapsed                  *int64            `json:"lapsed,omitzero"`
	Awaiting                *int64            `json:"awaiting,omitzero"`
	Rate                    Optional[float64] `json:"rate,omitzero"`
	Suppressed              bool              `json:"suppressed,omitempty"`
}

type HitRateReport struct {
	Meta
	Groups []HitRateGroup `json:"groups"`
}

// BuildHitRate shows withdrawn by the counterparty, lapsed and awaiting apart and leaves them out of the rate, which
// is won over won plus lost (LLD §2.5, R28). A group that submitted fewer than 3 Tenders is suppressed.
func BuildHitRate(req Request, asOf time.Time, rows []HitRateRow) HitRateReport {
	out := HitRateReport{Meta: req.meta(asOf), Groups: []HitRateGroup{}}
	for _, g := range groupByKey(rows, func(r HitRateRow) Key { return r.Key }) {
		var sum HitRateRow
		for _, r := range g.items {
			sum.Submitted += r.Submitted
			sum.Won += r.Won
			sum.Lost += r.Lost
			sum.WithdrawnByCounterparty += r.WithdrawnByCounterparty
			sum.Lapsed += r.Lapsed
			sum.Awaiting += r.Awaiting
		}
		group := HitRateGroup{GroupKey: keyOf(req.By, g.key)}
		if sum.Submitted < MinTenders {
			group.Suppressed = true
		} else {
			group.Submitted, group.Won, group.Lost = &sum.Submitted, &sum.Won, &sum.Lost
			group.WithdrawnByCounterparty, group.Lapsed, group.Awaiting = &sum.WithdrawnByCounterparty, &sum.Lapsed, &sum.Awaiting
			group.Rate = rateOf(sum.Won, sum.Lost)
		}
		out.Groups = append(out.Groups, group)
	}
	return out
}
