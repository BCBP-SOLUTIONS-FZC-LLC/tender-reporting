package report

import (
	"math/big"
	"slices"
	"strings"
	"time"
)

// The states the pipeline reads (LLD §2.5).
const (
	stateActive = "active"
	stateOnHold = "on_hold"
)

// PipelineCell is the Tenders of one state and one currency of estimated value. Currency is nil for a Tender with no
// currency; Valued counts the Tenders that carry a value, and Sum adds those values.
type PipelineCell struct {
	State    string
	Currency *string
	Tenders  int64
	Valued   int64
	Sum      *big.Rat
}

// HeldFromCell is the On hold Tenders held from one state (LLD §2.5).
type HeldFromCell struct {
	State   string
	Tenders int64
}

type PipelineInput struct {
	Cells []PipelineCell
	Held  []HeldFromCell
}

type HeldFromEntry struct {
	State      string `json:"state"`
	Count      *int64 `json:"count,omitzero"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

type PipelineGroup struct {
	State      string              `json:"state"`
	Count      *int64              `json:"count,omitzero"`
	Values     []Money             `json:"values,omitzero"`
	HeldFrom   []HeldFromEntry     `json:"held_from,omitzero"`
	BaseTotal  Optional[BaseTotal] `json:"base_total,omitzero"`
	Suppressed bool                `json:"suppressed,omitempty"`
}

// Capacity is the bid capacity in use: a count, or suppressed below 3 or when a part of it is (LLD §2.5 item 6).
type Capacity struct {
	Count      *int64 `json:"count,omitzero"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

type PipelineReport struct {
	Meta
	BaseFields
	CapacityUsed Capacity        `json:"capacity_used"`
	Groups       []PipelineGroup `json:"groups"`
}

// BuildPipeline groups the Tenders by state (LLD §2.5). The On hold group counts its Tenders by the state each was
// held from, and the bid capacity in use is the Active Tenders plus those held from Active.
func BuildPipeline(req Request, asOf time.Time, in PipelineInput, conv *Converter) PipelineReport {
	out := PipelineReport{Meta: req.meta(asOf), Groups: []PipelineGroup{}}
	byState := map[string][]PipelineCell{}
	for _, c := range in.Cells {
		byState[c.State] = append(byState[c.State], c)
	}
	states := make([]string, 0, len(byState))
	for s := range byState {
		states = append(states, s)
	}
	slices.Sort(states)

	var active int64
	var activeHidden, onHoldHidden bool
	for _, state := range states {
		cells := byState[state]
		var tenders int64
		values := make([]valueCell, 0, len(cells))
		for _, c := range cells {
			tenders += c.Tenders
			values = append(values, valueCell{currency: c.Currency, valued: c.Valued, sum: c.Sum})
		}
		if state == stateActive {
			active = tenders
		}
		g := PipelineGroup{State: state}
		if tenders < MinTenders {
			g.Suppressed = true
			activeHidden = activeHidden || state == stateActive
			onHoldHidden = onHoldHidden || state == stateOnHold
			out.Groups = append(out.Groups, g)
			continue
		}
		var lines []Line
		g.Count = &tenders
		g.Values, lines = moneyEntries(values)
		if state == stateOnHold {
			g.HeldFrom = heldFrom(in.Held)
		}
		g.BaseTotal = conv.GroupTotal(lines)
		out.Groups = append(out.Groups, g)
	}

	capacity := active
	var heldActive int64
	for _, h := range in.Held {
		if h.State == stateActive {
			heldActive += h.Tenders
		}
	}
	capacity += heldActive
	// A sum is suppressed when any of its parts is (LLD §2.5): the Active group, and the held-from-Active entry, which
	// is hidden with its group or by a small sibling. A part that counts no Tender hides nothing.
	siblingHidden := slices.ContainsFunc(in.Held, func(c HeldFromCell) bool { return c.Tenders < MinTenders })
	partHidden := activeHidden || (heldActive > 0 && (onHoldHidden || siblingHidden))
	out.CapacityUsed = Capacity{Suppressed: capacity < MinTenders || partHidden}
	if !out.CapacityUsed.Suppressed {
		out.CapacityUsed.Count = &capacity
	}
	out.BaseFields = conv.Fields()
	return out
}

// heldFrom lists the On hold breakdown by state. One entry below 3 Tenders suppresses every entry, so a hidden entry
// cannot be found by subtracting the others from the group's count (LLD §2.5).
func heldFrom(cells []HeldFromCell) []HeldFromEntry {
	sorted := slices.Clone(cells)
	slices.SortFunc(sorted, func(a, b HeldFromCell) int { return strings.Compare(a.State, b.State) })
	hide := slices.ContainsFunc(sorted, func(c HeldFromCell) bool { return c.Tenders < MinTenders })
	out := make([]HeldFromEntry, 0, len(sorted))
	for _, c := range sorted {
		if hide {
			out = append(out, HeldFromEntry{State: c.State, Suppressed: true})
			continue
		}
		n := c.Tenders
		out = append(out, HeldFromEntry{State: c.State, Count: &n})
	}
	return out
}
