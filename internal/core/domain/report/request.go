package report

import (
	"net/url"
	"slices"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

// The six reports (LLD §2.5).
const (
	Pipeline       = "pipeline"
	HitRate        = "hit-rate"
	AwardedValue   = "awarded-value"
	BidCost        = "bid-cost"
	OutcomeReasons = "outcome-reasons"
	Competitors    = "competitors"
)

const (
	paramFrom      = "from"
	paramTo        = "to"
	paramBy        = "by"
	paramBaseTotal = "base_total"
)

// params are the query parameters each report takes (LLD §4.4); any other answers 400.
var params = map[string][]string{
	Pipeline:       {paramBaseTotal},
	HitRate:        {paramFrom, paramTo, paramBy},
	AwardedValue:   {paramFrom, paramTo, paramBy, paramBaseTotal},
	BidCost:        {paramFrom, paramTo, paramBy, paramBaseTotal},
	OutcomeReasons: {paramFrom, paramTo},
	Competitors:    {paramFrom, paramTo},
}

// maxPeriodYears is the longest period a report spans (LLD §4.3 item 4).
const maxPeriodYears = 10

// Request is a report asked for, validated. From and To are UTC dates, both inclusive.
type Request struct {
	Report    string
	From, To  *time.Time
	By        string
	BaseTotal bool
}

func invalid(field, message string) error {
	return errcode.New(errcode.ValidationFailed, "A parameter is invalid.").WithFields(errcode.FieldError{Field: field, Message: message})
}

// ParseRequest validates the path report and its query (LLD §4.3 item 4, §4.4).
func ParseRequest(report string, q url.Values) (Request, error) {
	taken, ok := params[report]
	if !ok {
		return Request{}, invalid("report", "one of pipeline, hit-rate, awarded-value, bid-cost, outcome-reasons or competitors")
	}
	for name, values := range q {
		if !slices.Contains(taken, name) {
			return Request{}, invalid(name, "this report does not take the parameter")
		}
		if len(values) != 1 || values[0] == "" {
			return Request{}, invalid(name, "one non-empty value")
		}
	}
	req := Request{Report: report}
	if slices.Contains(taken, paramFrom) {
		var err error
		if req.From, req.To, err = period(q); err != nil {
			return Request{}, err
		}
	}
	if slices.Contains(taken, paramBy) {
		req.By = q.Get(paramBy)
		switch req.By {
		case "":
			req.By = ByAll
		case ByClient, BySector, ByRegion, ByAll:
		default:
			return Request{}, invalid(paramBy, "client, sector, region or all")
		}
	}
	switch q.Get(paramBaseTotal) {
	case "", "false":
	case "true":
		req.BaseTotal = true
	default:
		return Request{}, invalid(paramBaseTotal, "true or false")
	}
	return req, nil
}

func period(q url.Values) (from, to *time.Time, err error) {
	var bounds [2]time.Time
	for i, name := range []string{paramFrom, paramTo} {
		raw := q.Get(name)
		if raw == "" {
			return nil, nil, invalid(name, "required, as a date")
		}
		t, perr := time.Parse(time.DateOnly, raw)
		if perr != nil {
			return nil, nil, invalid(name, "a date, as 2026-01-31")
		}
		bounds[i] = t
	}
	if bounds[1].Before(bounds[0]) {
		return nil, nil, invalid(paramTo, "on or after from")
	}
	if bounds[1].After(bounds[0].AddDate(maxPeriodYears, 0, 0)) {
		return nil, nil, invalid(paramTo, "at most 10 years after from")
	}
	return &bounds[0], &bounds[1], nil
}

// Meta is what every report's answer opens with (LLD §4.4). A parameter the report does not take is null.
type Meta struct {
	Report string    `json:"report"`
	From   *string   `json:"from"`
	To     *string   `json:"to"`
	By     *string   `json:"by"`
	AsOf   time.Time `json:"as_of"`
}

func (r Request) meta(asOf time.Time) Meta {
	m := Meta{Report: r.Report, AsOf: asOf}
	if r.From != nil {
		from, to := r.From.Format(time.DateOnly), r.To.Format(time.DateOnly)
		m.From, m.To = &from, &to
	}
	if r.By != "" {
		by := r.By
		m.By = &by
	}
	return m
}
