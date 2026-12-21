package report

import (
	"cmp"
	"math/big"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// CompetitorRow is one competitor named on one outcome record. Currency is the entry's own, or the outcome's when the
// entry has none (LLD §2.5); it is nil only when neither is set.
type CompetitorRow struct {
	OutcomeID uuid.UUID
	ClosedOn  time.Time
	Name      string
	Price     *big.Rat
	Currency  *string
}

type PriceEntry struct {
	Currency   string `json:"currency"`
	Lowest     string `json:"lowest,omitempty"`
	Highest    string `json:"highest,omitempty"`
	Median     string `json:"median,omitempty"`
	Suppressed bool   `json:"suppressed,omitempty"`
}

type CompetitorGroup struct {
	Name        string       `json:"name"`
	Appearances *int         `json:"appearances,omitzero"`
	Prices      []PriceEntry `json:"prices,omitzero"`
	Suppressed  bool         `json:"suppressed,omitempty"`
}

type CompetitorsReport struct {
	Meta
	Groups []CompetitorGroup `json:"groups"`
}

type competitor struct {
	rows     []CompetitorRow
	outcomes map[uuid.UUID]bool
	latest   CompetitorRow
}

// BuildCompetitors groups the competitors named on the outcome records by name, trimmed and compared ignoring case
// (LLD §2.5). A group counts the outcome records that name it, and a currency's prices the records that give a price in
// it; either below 3 is suppressed. The name is shown in the spelling of the most recent record.
func BuildCompetitors(req Request, asOf time.Time, rows []CompetitorRow) CompetitorsReport {
	out := CompetitorsReport{Meta: req.meta(asOf), Groups: []CompetitorGroup{}}
	byName := map[string]*competitor{}
	for _, r := range rows {
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" {
			continue
		}
		key := strings.ToLower(r.Name)
		c, ok := byName[key]
		if !ok {
			c = &competitor{outcomes: map[uuid.UUID]bool{}}
			byName[key] = c
		}
		c.rows = append(c.rows, r)
		c.outcomes[r.OutcomeID] = true
		if newer(r, c.latest) {
			c.latest = r
		}
	}
	keys := make([]string, 0, len(byName))
	for k := range byName {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		c := byName[k]
		g := CompetitorGroup{Name: c.latest.Name}
		if n := len(c.outcomes); n < MinTenders {
			g.Suppressed = true
		} else {
			g.Appearances = &n
			g.Prices = priceEntries(c.rows)
		}
		out.Groups = append(out.Groups, g)
	}
	return out
}

// newer orders outcome records by their closing date, then by id, which grows with time.
func newer(a, b CompetitorRow) bool {
	if b.OutcomeID == uuid.Nil {
		return true
	}
	return cmp.Or(a.ClosedOn.Compare(b.ClosedOn), strings.Compare(a.OutcomeID.String(), b.OutcomeID.String())) > 0
}

func priceEntries(rows []CompetitorRow) []PriceEntry {
	prices := map[string][]*big.Rat{}
	outcomes := map[string]map[uuid.UUID]bool{}
	for _, r := range rows {
		if r.Price == nil || r.Currency == nil {
			continue
		}
		prices[*r.Currency] = append(prices[*r.Currency], r.Price)
		if outcomes[*r.Currency] == nil {
			outcomes[*r.Currency] = map[uuid.UUID]bool{}
		}
		outcomes[*r.Currency][r.OutcomeID] = true
	}
	currencies := make([]string, 0, len(prices))
	for c := range prices {
		currencies = append(currencies, c)
	}
	slices.Sort(currencies)
	out := make([]PriceEntry, 0, len(currencies))
	for _, c := range currencies {
		if len(outcomes[c]) < MinTenders {
			out = append(out, PriceEntry{Currency: c, Suppressed: true})
			continue
		}
		values := prices[c]
		lowest, highest := slices.MinFunc(values, (*big.Rat).Cmp), slices.MaxFunc(values, (*big.Rat).Cmp)
		out = append(out, PriceEntry{Currency: c, Lowest: money(lowest), Highest: money(highest), Median: median(values)})
	}
	return out
}
