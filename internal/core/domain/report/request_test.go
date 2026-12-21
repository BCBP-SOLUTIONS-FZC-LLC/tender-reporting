package report

import (
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

func day(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }

func TestParseRequestReadsThePeriodTheGroupingAndTheBaseTotal(t *testing.T) {
	q := url.Values{"from": {"2026-01-01"}, "to": {"2026-12-31"}, "by": {"sector"}, "base_total": {"true"}}

	req, err := ParseRequest(AwardedValue, q)

	require.NoError(t, err)
	assert.Equal(t, AwardedValue, req.Report)
	assert.Equal(t, day(2026, 1, 1), *req.From)
	assert.Equal(t, day(2026, 12, 31), *req.To)
	assert.Equal(t, BySector, req.By)
	assert.True(t, req.BaseTotal)
}

func TestParseRequestDefaultsTheGroupingToAllAndTheBaseTotalToFalse(t *testing.T) {
	req, err := ParseRequest(BidCost, url.Values{"from": {"2026-01-01"}, "to": {"2026-01-01"}})

	require.NoError(t, err)
	assert.Equal(t, ByAll, req.By)
	assert.False(t, req.BaseTotal)
}

func TestParseRequestOfPipelineTakesNoPeriodAndNoGrouping(t *testing.T) {
	req, err := ParseRequest(Pipeline, url.Values{"base_total": {"false"}})

	require.NoError(t, err)
	assert.Nil(t, req.From)
	assert.Nil(t, req.To)
	assert.Empty(t, req.By)
}

func TestParseRequestRefusesAParameterTheReportDoesNotTake(t *testing.T) {
	period := url.Values{"from": {"2026-01-01"}, "to": {"2026-02-01"}}
	with := func(k, v string) url.Values {
		q := url.Values{"from": period["from"], "to": period["to"]}
		q.Set(k, v)
		return q
	}
	cases := map[string]struct {
		report string
		q      url.Values
		field  string
	}{
		"pipeline period":        {Pipeline, url.Values{"from": {"2026-01-01"}}, "from"},
		"pipeline period end":    {Pipeline, url.Values{"to": {"2026-01-01"}}, "to"},
		"pipeline grouping":      {Pipeline, url.Values{"by": {"all"}}, "by"},
		"hit rate base total":    {HitRate, with("base_total", "true"), "base_total"},
		"reasons grouping":       {OutcomeReasons, with("by", "client"), "by"},
		"reasons base total":     {OutcomeReasons, with("base_total", "false"), "base_total"},
		"competitors grouping":   {Competitors, with("by", "all"), "by"},
		"competitors base total": {Competitors, with("base_total", "true"), "base_total"},
		"unknown parameter":      {HitRate, with("limit", "5"), "limit"},
	}
	for name, c := range cases {
		_, err := ParseRequest(c.report, c.q)
		assertInvalid(t, err, c.field, name)
	}
}

func TestParseRequestRefusesWhatIsNotAReportOrAValue(t *testing.T) {
	period := func(extra ...string) url.Values {
		q := url.Values{"from": {"2026-01-01"}, "to": {"2026-02-01"}}
		for i := 0; i+1 < len(extra); i += 2 {
			q.Set(extra[i], extra[i+1])
		}
		return q
	}
	cases := map[string]struct {
		report string
		q      url.Values
		field  string
	}{
		"unknown report":          {"funnel", period(), "report"},
		"missing from":            {HitRate, url.Values{"to": {"2026-01-01"}}, "from"},
		"missing to":              {HitRate, url.Values{"from": {"2026-01-01"}}, "to"},
		"from not a date":         {HitRate, period("from", "01/02/2026"), "from"},
		"to with a time":          {HitRate, period("to", "2026-02-01T00:00:00Z"), "to"},
		"to before from":          {HitRate, period("to", "2025-12-31"), "to"},
		"longer than ten years":   {HitRate, period("to", "2036-01-02"), "to"},
		"grouping not offered":    {HitRate, period("by", "department"), "by"},
		"base total not a bool":   {BidCost, period("base_total", "yes"), "base_total"},
		"repeated parameter":      {HitRate, url.Values{"from": {"2026-01-01", "2026-01-02"}, "to": {"2026-02-01"}}, "from"},
		"empty value":             {HitRate, period("by", ""), "by"},
		"pipeline base total bad": {Pipeline, url.Values{"base_total": {"1"}}, "base_total"},
	}
	for name, c := range cases {
		_, err := ParseRequest(c.report, c.q)
		assertInvalid(t, err, c.field, name)
	}
}

func TestParseRequestAcceptsAPeriodOfExactlyTenYearsAndOfOneDay(t *testing.T) {
	_, err := ParseRequest(HitRate, url.Values{"from": {"2026-01-01"}, "to": {"2036-01-01"}})
	assert.NoError(t, err)
	_, err = ParseRequest(HitRate, url.Values{"from": {"2026-01-01"}, "to": {"2026-01-01"}})
	assert.NoError(t, err)
}

func assertInvalid(t *testing.T, err error, field, name string) {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, name)
	assert.Equal(t, errcode.ValidationFailed, e.Code, name)
	require.NotEmpty(t, e.Fields, name)
	assert.Equal(t, field, e.Fields[0].Field, name)
}

func TestRequestLabelsTheAnswerWithTheParametersTheReportTakes(t *testing.T) {
	from, to := day(2026, 1, 1), day(2026, 3, 31)

	full := Request{Report: BidCost, From: &from, To: &to, By: BySector}.meta(day(2026, 4, 1))
	assert.Equal(t, "bid-cost", full.Report)
	assert.Equal(t, "2026-01-01", *full.From)
	assert.Equal(t, "2026-03-31", *full.To)
	assert.Equal(t, "sector", *full.By)
	assert.Equal(t, day(2026, 4, 1), full.AsOf)

	bare := Request{Report: Pipeline}.meta(day(2026, 4, 1))
	assert.Nil(t, bare.From)
	assert.Nil(t, bare.To)
	assert.Nil(t, bare.By)
}
