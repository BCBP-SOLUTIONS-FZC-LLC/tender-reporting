package report

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// ReasonRow is the Tenders lost or declined for one reason category; Reason is nil when none was recorded.
type ReasonRow struct {
	FinalState string
	Reason     *string
	Tenders    int64
}

type OutcomeReasonsGroup struct {
	FinalState     string  `json:"final_state"`
	ReasonCategory *string `json:"reason_category"`
	Count          *int64  `json:"count,omitzero"`
	Suppressed     bool    `json:"suppressed,omitempty"`
}

type OutcomeReasonsReport struct {
	Meta
	Groups []OutcomeReasonsGroup `json:"groups"`
}

// BuildOutcomeReasons counts the lost and declined Tenders by final state and reason category (LLD §2.5); a group
// below 3 Tenders is suppressed.
func BuildOutcomeReasons(req Request, asOf time.Time, rows []ReasonRow) OutcomeReasonsReport {
	out := OutcomeReasonsReport{Meta: req.meta(asOf), Groups: []OutcomeReasonsGroup{}}
	sorted := slices.Clone(rows)
	slices.SortFunc(sorted, func(a, b ReasonRow) int {
		return cmp.Or(strings.Compare(a.FinalState, b.FinalState), compareNullsLast(a.Reason, b.Reason))
	})
	for _, r := range sorted {
		g := OutcomeReasonsGroup{FinalState: r.FinalState, ReasonCategory: r.Reason}
		if r.Tenders < MinTenders {
			g.Suppressed = true
		} else {
			n := r.Tenders
			g.Count = &n
		}
		out.Groups = append(out.Groups, g)
	}
	return out
}
