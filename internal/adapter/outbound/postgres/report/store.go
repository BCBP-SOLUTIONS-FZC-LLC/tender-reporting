// Package report reads the aggregates of the six analytics reports from the current generation of the read model, in the
// transaction of the context (LLD §2.5, §4.4).
package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/report/sqlcgen"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type Store struct {
	pool             *pgcommon.Pool
	analyticsTimeout time.Duration
}

var _ port.ReportStore = (*Store)(nil)

// New makes the store; analyticsTimeout is the statement timeout of an analytics query (LLD §8.1).
func New(pool *pgcommon.Pool, analyticsTimeout time.Duration) *Store {
	return &Store{pool: pool, analyticsTimeout: analyticsTimeout}
}

func (s *Store) run(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error { return fn(sqlcgen.New(db)) })
}

func (s *Store) UseAnalyticsTimeout(ctx context.Context) error {
	return s.run(ctx, func(q *sqlcgen.Queries) error {
		return q.SetAnalyticsTimeout(ctx, strconv.FormatInt(s.analyticsTimeout.Milliseconds(), 10))
	}) //nolint:wrapcheck // the caller names the operation
}

func (s *Store) RestrictedTenders(ctx context.Context, tenantID uuid.UUID, generation int32, scope port.RestrictedScope) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		out, err = q.RestrictedTenders(ctx, sqlcgen.RestrictedTendersParams{
			TenantID: tenantID, Generation: generation, WithTenders: scope.Tenders, WithOutcomes: scope.Outcomes,
		})
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

func date(f port.ReportFilter) (from, to pgtype.Date) {
	return pgtype.Date{Time: f.From, Valid: true}, pgtype.Date{Time: f.To, Valid: true}
}

// granted gives the query a list that is never null, as text: an empty one hides every restricted Tender.
func granted(f port.ReportFilter) []string {
	out := make([]string, len(f.Granted))
	for i, id := range f.Granted {
		out[i] = id.String()
	}
	return out
}

// decoder reads the text columns of a result, which the database writes in a form it can always read back, and keeps the
// first column it cannot: the caller checks once after the rows.
type decoder struct{ err error }

func (d *decoder) fail(what string, err error) {
	if d.err == nil {
		d.err = fmt.Errorf("%s: %w", what, err)
	}
}

func (d *decoder) amount(what, text string) *big.Rat {
	v, err := domain.ParseAmount(text)
	if err != nil {
		d.fail(what, err)
	}
	return v
}

// key reads the group key the queries build as one JSON object; a column the grouping does not use is null.
func (d *decoder) key(raw json.RawMessage) domain.Key {
	var k struct {
		ClientID *uuid.UUID `json:"client_id"`
		Sector   *string    `json:"sector"`
		Region   *string    `json:"region"`
	}
	if err := json.Unmarshal(raw, &k); err != nil {
		d.fail("group key", err)
	}
	return domain.Key{ClientID: k.ClientID, Sector: k.Sector, Region: k.Region}
}

func (s *Store) Pipeline(ctx context.Context, f port.ReportFilter) (domain.PipelineInput, error) {
	var in domain.PipelineInput
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		cells, err1 := q.PipelineCells(ctx, sqlcgen.PipelineCellsParams{TenantID: f.Tenant, Generation: f.Generation, Granted: granted(f)})
		held, err2 := q.PipelineHeldFrom(ctx, sqlcgen.PipelineHeldFromParams{TenantID: f.Tenant, Generation: f.Generation, Granted: granted(f)})
		var d decoder
		for _, c := range cells {
			in.Cells = append(in.Cells, domain.PipelineCell{
				State: c.State, Currency: c.Currency, Tenders: c.Tenders, Valued: c.Valued, Sum: d.amount("pipeline total", c.Total),
			})
		}
		for _, h := range held {
			in.Held = append(in.Held, domain.HeldFromCell{State: h.State, Tenders: h.Tenders})
		}
		return errors.Join(err1, err2, d.err)
	})
	return in, err
}

func (s *Store) HitRate(ctx context.Context, f port.ReportFilter) ([]domain.HitRateRow, error) {
	var out []domain.HitRateRow
	from, to := date(f)
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.HitRateRows(ctx, sqlcgen.HitRateRowsParams{
			By: f.By, TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		var d decoder
		for _, r := range rows {
			out = append(out, domain.HitRateRow{
				Key: d.key(r.GroupKey), Submitted: r.Submitted, Won: r.Won, Lost: r.Lost,
				WithdrawnByCounterparty: r.WithdrawnByCounterparty, Lapsed: r.Lapsed, Awaiting: r.Awaiting,
			})
		}
		return errors.Join(err, d.err)
	})
	return out, err
}

func (s *Store) AwardedValue(ctx context.Context, f port.ReportFilter) ([]domain.ValueCell, error) {
	var out []domain.ValueCell
	from, to := date(f)
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.AwardedValueCells(ctx, sqlcgen.AwardedValueCellsParams{
			By: f.By, TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		var d decoder
		for _, r := range rows {
			out = append(out, domain.ValueCell{
				Key: d.key(r.GroupKey), Currency: r.Currency, Tenders: r.Tenders, Valued: r.Valued, Sum: d.amount("awarded value total", r.Total),
			})
		}
		return errors.Join(err, d.err)
	})
	return out, err
}

func (s *Store) BidCost(ctx context.Context, f port.ReportFilter) (domain.BidCostInput, error) {
	var in domain.BidCostInput
	from, to := date(f)
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		cells, err1 := q.BidCostCells(ctx, sqlcgen.BidCostCellsParams{
			By: f.By, TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		cats, err2 := q.BidCostCategoryCells(ctx, sqlcgen.BidCostCategoryCellsParams{
			By: f.By, TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		var d decoder
		for _, c := range cells {
			in.Cells = append(in.Cells, domain.CostCell{
				Key: d.key(c.GroupKey), Currency: c.Currency, Tenders: c.Tenders, HoursCount: c.HoursCount, AmountCount: c.AmountCount,
				Hours: d.amount("bid cost hours", c.Hours), Amount: d.amount("bid cost amount", c.Amount),
			})
		}
		for _, c := range cats {
			in.Categories = append(in.Categories, domain.CategoryCell{
				Key: d.key(c.GroupKey), Currency: c.Currency, Category: c.Category, Tenders: c.Tenders, Sum: d.amount("bid cost category", c.Total),
			})
		}
		return errors.Join(err1, err2, d.err)
	})
	return in, err
}

func (s *Store) OutcomeReasons(ctx context.Context, f port.ReportFilter) ([]domain.ReasonRow, error) {
	var out []domain.ReasonRow
	from, to := date(f)
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.OutcomeReasonRows(ctx, sqlcgen.OutcomeReasonRowsParams{
			TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		for _, r := range rows {
			out = append(out, domain.ReasonRow{FinalState: r.FinalState, Reason: r.Reason, Tenders: r.Tenders})
		}
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

// competitor is one element of an outcome's competitors column (LLD §3.6). A price is a decimal string.
type competitor struct {
	Name     string  `json:"name"`
	Price    *string `json:"price"`
	Currency *string `json:"currency"`
}

func (s *Store) Competitors(ctx context.Context, f port.ReportFilter) ([]domain.CompetitorRow, error) {
	var out []domain.CompetitorRow
	from, to := date(f)
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.CompetitorRows(ctx, sqlcgen.CompetitorRowsParams{
			TenantID: f.Tenant, Generation: f.Generation, FromDate: from, ToDate: to, Granted: granted(f),
		})
		var d decoder
		for _, r := range rows {
			var c competitor
			if err := json.Unmarshal(r.Competitor, &c); err != nil {
				d.fail("competitor", err)
			}
			row := domain.CompetitorRow{OutcomeID: r.OutcomeID, ClosedOn: r.ClosedOn.Time, Name: c.Name, Currency: r.OutcomeCurrency}
			if c.Currency != nil && strings.TrimSpace(*c.Currency) != "" {
				row.Currency = c.Currency
			}
			if c.Price != nil {
				row.Price = d.amount("competitor price", *c.Price)
			}
			out = append(out, row)
		}
		return errors.Join(err, d.err)
	})
	return out, err
}

func (s *Store) Rates(ctx context.Context, tenantID uuid.UUID, generation int32) (domain.Rates, error) {
	var out domain.Rates
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.ExchangeRates(ctx, sqlcgen.ExchangeRatesParams{TenantID: tenantID, Generation: generation})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		var entries []domain.Rate
		var d decoder
		if err == nil {
			var raw []struct {
				Currency string `json:"currency"`
				Rate     string `json:"rate"`
				AsOf     string `json:"as_of"`
			}
			if err := json.Unmarshal(row.Rates, &raw); err != nil {
				d.fail("exchange rates", err)
			}
			for _, e := range raw {
				entries = append(entries, domain.Rate{Currency: e.Currency, Rate: e.Rate, AsOf: e.AsOf})
			}
		}
		out = domain.Rates{BaseCurrency: row.BaseCurrency, Entries: entries}
		return errors.Join(err, d.err)
	})
	return out, err
}
