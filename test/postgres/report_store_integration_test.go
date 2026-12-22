//go:build integration

package postgres_test

import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	reportstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// reportRig seeds one tenant of its own through the worker pool and reads it through the app pool, as the API does.
type reportRig struct {
	*storeRig
	reports *reportstore.Store
	read    *postgres.Transactor
}

const current int32 = 2

func newReportRig(t *testing.T) *reportRig {
	t.Helper()
	pool := appPool(t)
	return &reportRig{storeRig: newStoreRig(t), reports: reportstore.New(pool, 15*time.Second), read: postgres.NewTransactor(pool, port.NopMetrics{})}
}

func (r *reportRig) inSnapshot(fn func(ctx context.Context)) {
	r.t.Helper()
	require.NoError(r.t, r.read.RunInSnapshot(context.Background(), r.tenant, func(ctx context.Context) error { fn(ctx); return nil }))
}

func (r *reportRig) filter(from, to string, by string, granted ...uuid.UUID) port.ReportFilter {
	f := port.ReportFilter{Tenant: r.tenant, Generation: current, Granted: granted, By: by}
	if from != "" {
		f.From, f.To = day(r.t, from), day(r.t, to)
	}
	return f
}

func day(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, s)
	require.NoError(t, err)
	return d
}

func at(s string) *time.Time {
	d, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &d
}

func str(v *string) string {
	if v == nil {
		return "-"
	}
	return *v
}

func rat(v *big.Rat) string {
	if v == nil {
		return "-"
	}
	return v.FloatString(2)
}

func keyOf(k domain.Key) string {
	client := "-"
	if k.ClientID != nil {
		client = k.ClientID.String()
	}
	return client + "/" + str(k.Sector) + "/" + str(k.Region)
}

// won is an outcome of the generation under test; each test sets what it reads.
func won(tender uuid.UUID, seq int64, closed string, edit func(*readmodel.Outcome)) readmodel.Outcome {
	o := readmodel.Outcome{
		OutcomeID: newID(), TenderID: tender, FinalState: "won", ClosedOn: day2(closed), BidCostByCategory: map[string]string{},
		Competitors: []readmodel.Competitor{}, RecordVersion: 1, Seq: seq,
	}
	if edit != nil {
		edit(&o)
	}
	return o
}

func day2(s string) time.Time {
	d, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return d
}

func TestPipelineCountsTheCurrentGenerationByStateAndCurrencyAndLeavesOutRestrictedTendersWithoutAGrant(t *testing.T) {
	r := newReportRig(t)
	tender := func(state string, held *string, value, currency *string, restricted bool, generation int32) uuid.UUID {
		id := newID()
		r.apply(generation,
			readmodel.TenderDetails{TenderID: id, Seq: 1, EstimatedValue: value, Currency: currency},
			readmodel.TenderState{TenderID: id, Seq: 1, State: state, HeldFromState: held, StateChangedAt: t0})
		if restricted {
			r.apply(generation, readmodel.TenderRestricted{TenderID: id})
		}
		return id
	}
	usd, eur, active, submitted := sptr("USD"), sptr("EUR"), sptr("active"), sptr("submitted")
	tender("active", nil, sptr("100.00"), usd, false, current)
	tender("active", nil, sptr("50.50"), usd, false, current)
	tender("active", nil, sptr("10.00"), eur, false, current)
	tender("on_hold", active, sptr("20.00"), usd, false, current)
	tender("on_hold", submitted, nil, nil, false, current)
	tender("lost", nil, sptr("999.00"), usd, false, current)
	hidden := tender("active", nil, sptr("5.00"), usd, true, current)
	tender("active", nil, sptr("1000.00"), usd, false, current-1)

	cells := func(f port.ReportFilter) (out []string, held []string) {
		r.inSnapshot(func(ctx context.Context) {
			in, err := r.reports.Pipeline(ctx, f)
			require.NoError(t, err)
			for _, c := range in.Cells {
				out = append(out, fmt.Sprintf("%s/%s/%d/%d/%s", c.State, str(c.Currency), c.Tenders, c.Valued, rat(c.Sum)))
			}
			for _, h := range in.Held {
				held = append(held, fmt.Sprintf("%s/%d", h.State, h.Tenders))
			}
		})
		return out, held
	}

	got, held := cells(r.filter("", "", ""))
	assert.ElementsMatch(t, []string{"active/USD/2/2/150.50", "active/EUR/1/1/10.00", "on_hold/USD/1/1/20.00", "on_hold/-/1/0/0.00"}, got)
	assert.ElementsMatch(t, []string{"active/1", "submitted/1"}, held)

	got, _ = cells(r.filter("", "", "", hidden))
	assert.Contains(t, got, "active/USD/3/3/155.50", "a grant brings the restricted Tender back")
}

func TestEveryReportQueryRunsThroughAPoolInPgBouncerMode(t *testing.T) {
	r := newReportRig(t)
	bouncer := testDatabase
	bouncer.PGBouncerMode = true
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app_bouncer", Role: postgres.RoleApp, TenantScoped: true}, bouncer)
	require.NoError(t, err)
	store, tx := reportstore.New(pool, 15*time.Second), postgres.NewTransactor(pool, port.NopMetrics{})
	someone := newID()
	f := r.filter("2026-01-01", "2026-06-30", domain.BySector, someone)
	f.Granted = []uuid.UUID{someone}

	require.NoError(t, tx.RunInSnapshot(context.Background(), r.tenant, func(ctx context.Context) error {
		for name, call := range map[string]func() error{
			"restricted": func() error {
				_, err := store.RestrictedTenders(ctx, r.tenant, current, port.RestrictedScope{Tenders: true, Outcomes: true})
				return err
			},
			"pipeline":   func() error { _, err := store.Pipeline(ctx, f); return err },
			"hit-rate":   func() error { _, err := store.HitRate(ctx, f); return err },
			"awarded":    func() error { _, err := store.AwardedValue(ctx, f); return err },
			"bid-cost":   func() error { _, err := store.BidCost(ctx, f); return err },
			"reasons":    func() error { _, err := store.OutcomeReasons(ctx, f); return err },
			"competitor": func() error { _, err := store.Competitors(ctx, f); return err },
			"rates":      func() error { _, err := store.Rates(ctx, r.tenant, current); return err },
			"timeout":    func() error { return store.UseAnalyticsTimeout(ctx) },
		} {
			assert.NoError(t, call(), name)
		}
		return nil
	}))
}

func TestEveryReportQueryReturnsTheDatabaseErrorOfACancelledRequest(t *testing.T) {
	r := newReportRig(t)
	f := r.filter("2026-01-01", "2026-06-30", domain.ByAll)

	r.inSnapshot(func(ctx context.Context) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		for name, call := range map[string]func() error{
			"restricted": func() error {
				_, err := r.reports.RestrictedTenders(ctx, r.tenant, current, port.RestrictedScope{Tenders: true})
				return err
			},
			"pipeline":   func() error { _, err := r.reports.Pipeline(ctx, f); return err },
			"hit-rate":   func() error { _, err := r.reports.HitRate(ctx, f); return err },
			"awarded":    func() error { _, err := r.reports.AwardedValue(ctx, f); return err },
			"bid-cost":   func() error { _, err := r.reports.BidCost(ctx, f); return err },
			"reasons":    func() error { _, err := r.reports.OutcomeReasons(ctx, f); return err },
			"competitor": func() error { _, err := r.reports.Competitors(ctx, f); return err },
			"rates":      func() error { _, err := r.reports.Rates(ctx, r.tenant, current); return err },
		} {
			assert.ErrorIs(t, call(), context.Canceled, name)
		}
	})
}

func TestHitRateCountsSubmittedOutcomesAndAwaitingTendersInThePeriodAndEachGrouping(t *testing.T) {
	r := newReportRig(t)
	clientA, clientB := newID(), newID()
	outcome := func(final string, submitted string, edit func(*readmodel.Outcome)) {
		r.apply(current, won(newID(), 1, "2026-07-15", func(o *readmodel.Outcome) {
			o.FinalState, o.SubmittedAt = final, at(submitted)
			if edit != nil {
				edit(o)
			}
		}))
	}
	energyA := func(o *readmodel.Outcome) { o.Sector, o.ClientID = sptr("energy"), &clientA }
	railB := func(o *readmodel.Outcome) { o.Sector, o.ClientID = sptr("rail"), &clientB }
	company, counterparty := sptr("company"), sptr("counterparty")
	outcome("won", "2026-01-01T00:00:00Z", energyA)
	outcome("contracted", "2026-06-30T23:59:59Z", energyA)
	outcome("lost", "2026-03-01T09:00:00Z", energyA)
	outcome("withdrawn", "2026-03-02T09:00:00Z", func(o *readmodel.Outcome) { energyA(o); o.WithdrawnBy = counterparty })
	outcome("withdrawn", "2026-03-03T09:00:00Z", func(o *readmodel.Outcome) { railB(o); o.WithdrawnBy = company })
	outcome("withdrawn", "2026-03-04T09:00:00Z", railB)
	outcome("lapsed", "2026-03-05T09:00:00Z", railB)
	outcome("won", "2026-07-01T00:00:00Z", railB)
	outcome("won", "2025-12-31T23:59:59Z", railB)
	outcome("won", "2026-03-06T09:00:00Z", func(o *readmodel.Outcome) { railB(o); o.Restricted = true })
	r.apply(current-1, won(newID(), 1, "2026-02-01", func(o *readmodel.Outcome) { o.SubmittedAt = at("2026-02-01T10:00:00Z") }))

	awaiting := newID()
	r.apply(current,
		readmodel.TenderDetails{TenderID: awaiting, Seq: 1, ClientID: &clientB, Sector: sptr("rail")},
		readmodel.TenderState{TenderID: awaiting, Seq: 1, State: "submitted", StateChangedAt: t0},
		readmodel.Record{RecordID: newID(), RecordType: readmodel.RecordSubmission, TenderID: awaiting, Kind: sptr("main_offer"), OccurredAt: *at("2026-04-10T10:00:00Z"), Seq: 1},
		readmodel.Record{RecordID: newID(), RecordType: readmodel.RecordSubmission, TenderID: awaiting, Kind: sptr("main_offer"), OccurredAt: *at("2026-08-10T10:00:00Z"), Seq: 2})
	late := newID()
	r.apply(current,
		readmodel.TenderState{TenderID: late, Seq: 1, State: "active", StateChangedAt: t0},
		readmodel.Record{RecordID: newID(), RecordType: readmodel.RecordSubmission, TenderID: late, Kind: sptr("main_offer"), OccurredAt: *at("2026-09-10T10:00:00Z"), Seq: 1})

	rows := func(by string) (out []string) {
		r.inSnapshot(func(ctx context.Context) {
			got, err := r.reports.HitRate(ctx, r.filter("2026-01-01", "2026-06-30", by))
			require.NoError(t, err)
			for _, h := range got {
				out = append(out, fmt.Sprintf("%s:%d/%d/%d/%d/%d/%d", keyOf(h.Key), h.Submitted, h.Won, h.Lost, h.WithdrawnByCounterparty, h.Lapsed, h.Awaiting))
			}
		})
		return out
	}

	assert.Equal(t, []string{"-/-/-:8/2/3/1/1/1"}, rows(domain.ByAll), "the period holds both ends, a withdrawal by the company is lost, and a restricted Tender is left out")
	assert.ElementsMatch(t, []string{"-/energy/-:4/2/1/1/0/0", "-/rail/-:4/0/2/0/1/1"}, rows(domain.BySector))
	assert.ElementsMatch(t, []string{
		clientA.String() + "/-/-:4/2/1/1/0/0", clientB.String() + "/-/-:4/0/2/0/1/1",
	}, rows(domain.ByClient))
	assert.ElementsMatch(t, []string{"-/-/-:8/2/3/1/1/1"}, rows(domain.ByRegion), "outcomes with no region group under no region")
}

func TestAwardedValueSumsWonAndContractedOutcomesClosedInThePeriodPerCurrency(t *testing.T) {
	r := newReportRig(t)
	sector := func(s string) func(*readmodel.Outcome) {
		return func(o *readmodel.Outcome) { o.Sector = sptr(s) }
	}
	award := func(final, closed, sectorName, value, currency string) {
		r.apply(current, won(newID(), 1, closed, func(o *readmodel.Outcome) {
			sector(sectorName)(o)
			o.FinalState, o.AwardedValue, o.Currency = final, sptr(value), sptr(currency)
		}))
	}
	award("won", "2026-01-01", "energy", "100.10", "USD")
	award("contracted", "2026-06-30", "energy", "200.20", "USD")
	award("won", "2026-03-01", "energy", "50.00", "EUR")
	award("won", "2026-03-01", "rail", "10.00", "USD")
	award("lost", "2026-03-01", "rail", "999.00", "USD")
	award("won", "2026-07-01", "rail", "999.00", "USD")
	award("won", "2025-12-31", "rail", "999.00", "USD")
	r.apply(current, won(newID(), 1, "2026-03-01", func(o *readmodel.Outcome) {
		o.AwardedValue, o.Currency, o.Restricted = sptr("999.00"), sptr("USD"), true
	}))
	r.apply(current-1, won(newID(), 1, "2026-03-01", func(o *readmodel.Outcome) { o.AwardedValue, o.Currency = sptr("999.00"), sptr("USD") }))
	r.apply(current, won(newID(), 1, "2026-03-02", func(o *readmodel.Outcome) { o.Sector = sptr("rail") }))

	rows := func(by string) (out []string) {
		r.inSnapshot(func(ctx context.Context) {
			got, err := r.reports.AwardedValue(ctx, r.filter("2026-01-01", "2026-06-30", by))
			require.NoError(t, err)
			for _, c := range got {
				out = append(out, fmt.Sprintf("%s:%s/%d/%d/%s", keyOf(c.Key), str(c.Currency), c.Tenders, c.Valued, rat(c.Sum)))
			}
		})
		return out
	}

	assert.ElementsMatch(t, []string{
		"-/-/-:USD/3/3/310.30", "-/-/-:EUR/1/1/50.00", "-/-/-:-/1/0/0.00",
	}, rows(domain.ByAll))
	assert.ElementsMatch(t, []string{
		"-/energy/-:USD/2/2/300.30", "-/energy/-:EUR/1/1/50.00", "-/rail/-:USD/1/1/10.00", "-/rail/-:-/1/0/0.00",
	}, rows(domain.BySector))
}

func TestBidCostSumsHoursAndAmountsAndEachCategoryPerCurrency(t *testing.T) {
	r := newReportRig(t)
	cost := func(closed string, hours, amount, currency *string, categories map[string]string, restricted bool) {
		r.apply(current, won(newID(), 1, closed, func(o *readmodel.Outcome) {
			o.Sector, o.BidCostHours, o.BidCostAmount, o.BidCostCurrency = sptr("energy"), hours, amount, currency
			o.BidCostByCategory, o.Restricted = categories, restricted
		}))
	}
	usd := sptr("USD")
	cost("2026-02-01", sptr("10.50"), sptr("1000.00"), usd, map[string]string{"travel": "400.00", "legal": "600.00"}, false)
	cost("2026-02-02", sptr("4.25"), sptr("500.00"), usd, map[string]string{"travel": "100.00"}, false)
	cost("2026-02-03", nil, sptr("70.00"), sptr("EUR"), map[string]string{}, false)
	cost("2026-02-04", sptr("2.00"), nil, nil, map[string]string{}, false)
	cost("2026-02-05", nil, nil, nil, map[string]string{}, false)
	cost("2026-02-06", sptr("1.00"), sptr("9.00"), usd, map[string]string{"travel": "9.00"}, true)
	cost("2026-07-01", sptr("1.00"), sptr("9.00"), usd, map[string]string{"travel": "9.00"}, false)

	var cells, categories []string
	r.inSnapshot(func(ctx context.Context) {
		got, err := r.reports.BidCost(ctx, r.filter("2026-01-01", "2026-06-30", domain.BySector))
		require.NoError(t, err)
		for _, c := range got.Cells {
			cells = append(cells, fmt.Sprintf("%s:%s/%d/%d/%d/%s/%s", keyOf(c.Key), str(c.Currency), c.Tenders, c.HoursCount, c.AmountCount, rat(c.Hours), rat(c.Amount)))
		}
		for _, c := range got.Categories {
			categories = append(categories, fmt.Sprintf("%s:%s/%s/%d/%s", keyOf(c.Key), c.Currency, c.Category, c.Tenders, rat(c.Sum)))
		}
	})

	assert.ElementsMatch(t, []string{"-/energy/-:USD/2/2/2/14.75/1500.00", "-/energy/-:EUR/1/0/1/0.00/70.00", "-/energy/-:-/1/1/0/2.00/0.00"}, cells)
	assert.ElementsMatch(t, []string{"-/energy/-:USD/travel/2/500.00", "-/energy/-:USD/legal/1/600.00"}, categories)
}

func TestOutcomeReasonsCountsLostAndDeclinedOutcomesClosedInThePeriodByReason(t *testing.T) {
	r := newReportRig(t)
	closed := func(final, date string, reason *string, restricted bool) {
		r.apply(current, won(newID(), 1, date, func(o *readmodel.Outcome) { o.FinalState, o.ReasonCategory, o.Restricted = final, reason, restricted }))
	}
	price, none := sptr("price"), (*string)(nil)
	closed("lost", "2026-01-01", price, false)
	closed("lost", "2026-06-30", price, false)
	closed("lost", "2026-03-01", none, false)
	closed("declined", "2026-03-01", price, false)
	closed("won", "2026-03-01", price, false)
	closed("lost", "2026-07-01", price, false)
	closed("lost", "2026-03-01", price, true)

	var got []string
	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.reports.OutcomeReasons(ctx, r.filter("2026-01-01", "2026-06-30", ""))
		require.NoError(t, err)
		for _, row := range rows {
			got = append(got, fmt.Sprintf("%s/%s/%d", row.FinalState, str(row.Reason), row.Tenders))
		}
	})

	assert.ElementsMatch(t, []string{"lost/price/2", "lost/-/1", "declined/price/1"}, got)
}

func TestCompetitorsReadsEachNamedCompetitorWithTheOutcomesCurrencyWhenItGivesNone(t *testing.T) {
	r := newReportRig(t)
	first := won(newID(), 1, "2026-02-01", func(o *readmodel.Outcome) {
		o.Currency = sptr("USD")
		o.Competitors = []readmodel.Competitor{{Name: "Acme", Price: sptr("50.00")}, {Name: "Bolt", Price: sptr("70.00"), Currency: sptr("EUR")}, {Name: "Cog"}, {Name: "Dee", Price: sptr("10.00"), Currency: sptr("  ")}}
	})
	r.apply(current, first)
	r.apply(current, won(newID(), 1, "2026-07-01", func(o *readmodel.Outcome) { o.Competitors = []readmodel.Competitor{{Name: "Late"}} }))
	r.apply(current, won(newID(), 1, "2026-02-02", func(o *readmodel.Outcome) {
		o.Restricted, o.Competitors = true, []readmodel.Competitor{{Name: "Hidden"}}
	}))

	var got []string
	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.reports.Competitors(ctx, r.filter("2026-01-01", "2026-06-30", ""))
		require.NoError(t, err)
		for _, c := range rows {
			assert.Equal(t, first.OutcomeID, c.OutcomeID)
			assert.True(t, c.ClosedOn.Equal(day(t, "2026-02-01")))
			got = append(got, fmt.Sprintf("%s/%s/%s", c.Name, rat(c.Price), str(c.Currency)))
		}
	})

	assert.ElementsMatch(t, []string{"Acme/50.00/USD", "Bolt/70.00/EUR", "Cog/-/USD", "Dee/10.00/USD"}, got, "a missing or blank currency takes the outcome's")
}

func TestRestrictedTendersListsTheScopeInTheGenerationOnly(t *testing.T) {
	r := newReportRig(t)
	tender, outcomeOnly, other := newID(), newID(), newID()
	r.apply(current, readmodel.TenderState{TenderID: tender, Seq: 1, State: "active", StateChangedAt: t0}, readmodel.TenderRestricted{TenderID: tender})
	r.apply(current, won(outcomeOnly, 1, "2026-02-01", func(o *readmodel.Outcome) { o.Restricted = true }))
	r.apply(current-1, readmodel.TenderState{TenderID: other, Seq: 1, State: "active", StateChangedAt: t0}, readmodel.TenderRestricted{TenderID: other})

	list := func(scope port.RestrictedScope) (out []uuid.UUID) {
		r.inSnapshot(func(ctx context.Context) {
			var err error
			out, err = r.reports.RestrictedTenders(ctx, r.tenant, current, scope)
			require.NoError(t, err)
		})
		return out
	}

	assert.Equal(t, []uuid.UUID{tender}, list(port.RestrictedScope{Tenders: true}))
	assert.Equal(t, []uuid.UUID{outcomeOnly}, list(port.RestrictedScope{Outcomes: true}))
	assert.ElementsMatch(t, []uuid.UUID{tender, outcomeOnly}, list(port.RestrictedScope{Tenders: true, Outcomes: true}))
	assert.Empty(t, list(port.RestrictedScope{}))
}

func TestRatesReadsTheBaseCurrencyAndTheRateListOfTheGenerationAndNothingForATenantWithNone(t *testing.T) {
	r := newReportRig(t)
	var none domain.Rates
	r.inSnapshot(func(ctx context.Context) {
		var err error
		none, err = r.reports.Rates(ctx, r.tenant, current)
		require.NoError(t, err)
	})
	assert.Nil(t, none.BaseCurrency)
	assert.Empty(t, none.Entries)

	r.apply(current, readmodel.ExchangeRates{
		BaseCurrency: sptr("USD"), SettingsVersion: 1,
		Rates: []readmodel.Rate{{Currency: "EUR", Rate: "1.10", AsOf: "2026-12-01"}},
	})
	var got domain.Rates
	r.inSnapshot(func(ctx context.Context) {
		var err error
		got, err = r.reports.Rates(ctx, r.tenant, current)
		require.NoError(t, err)
	})

	require.NotNil(t, got.BaseCurrency)
	assert.Equal(t, "USD", *got.BaseCurrency)
	assert.Equal(t, []domain.Rate{{Currency: "EUR", Rate: "1.10", AsOf: "2026-12-01"}}, got.Entries)
}

func TestAnalyticsTimeoutHoldsTheConfiguredTimeForTheTransactionOnly(t *testing.T) {
	r := newReportRig(t)
	r.reports = reportstore.New(appPool(t), 7*time.Second)
	show := func(ctx context.Context) string {
		var v string
		require.NoError(t, postgres.Exec(ctx, appPool(t), func(db postgres.DBTX) error {
			return db.QueryRow(ctx, "SHOW statement_timeout").Scan(&v)
		}))
		return v
	}
	var before, during string
	r.inSnapshot(func(ctx context.Context) {
		before = show(ctx)
		require.NoError(t, r.reports.UseAnalyticsTimeout(ctx))
		during = show(ctx)
	})
	var after string
	r.inSnapshot(func(ctx context.Context) { after = show(ctx) })

	assert.Equal(t, "7s", during)
	assert.Equal(t, before, after, "the setting ends with the transaction")
	assert.NotEqual(t, "7s", before)
}
