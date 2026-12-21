// Package report serves the six analytics reports (LLD §2.5, §4.4): the reader's standing, the tenant's read model and
// its restricted Tenders, and the report built from the current generation.
package report

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// seedingRetry is the Retry-After of a tenant whose first rebuild has not finished (LLD §4.3 item 3).
const seedingRetry = 30 * time.Second

var errNoIdentity = errors.New("the request carries no identity")

type Deps struct {
	Tx          port.Transactor
	States      port.TenantStates
	Store       port.ReportStore
	ACL         port.TenderACL
	Departments port.Departments
}

type Service struct{ d Deps }

func New(d Deps) *Service { return &Service{d: d} }

// gate is what a report reads of the tenant's state row, in the transaction of the read.
type gate struct {
	generation int32
	asOf       time.Time
}

// Report answers a report for the reader in ctx. The restricted Tenders are listed in one transaction, the reader's
// grants on them read from the Tender ACL Service outside any transaction (LLD §7.3), and the figures read in a
// repeatable-read transaction whose rows leave out every restricted Tender without a grant; a restricted Tender that
// appears between the two is therefore never shown. With no restricted Tender the one transaction does both (LLD §4.3
// item 1).
func (s *Service) Report(ctx context.Context, req report.Request) (any, error) {
	id, ok := identity.From(ctx)
	if !ok {
		return nil, errcode.Wrap(errcode.InternalError, "", errNoIdentity)
	}
	scope, known := scopeOf(req.Report)
	if !known {
		return nil, errcode.New(errcode.InternalError, "")
	}
	if err := s.authorize(ctx, id); err != nil {
		return nil, err
	}
	var (
		out        any
		restricted []uuid.UUID
	)
	err := s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
		g, err := s.open(ctx, id.TenantID)
		if err != nil {
			return err
		}
		if restricted, err = s.d.Store.RestrictedTenders(ctx, id.TenantID, g.generation, scope); err != nil {
			return fmt.Errorf("list restricted Tenders: %w", err)
		}
		if len(restricted) == 0 {
			out, err = s.build(ctx, id.TenantID, g, req, []uuid.UUID{})
		}
		return err
	})
	if err != nil || out != nil {
		return out, err
	}
	granted, err := s.grants(ctx, id, restricted)
	if err != nil {
		return nil, err
	}
	err = s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
		g, err := s.open(ctx, id.TenantID)
		if err != nil {
			return err
		}
		out, err = s.build(ctx, id.TenantID, g, req, granted)
		return err
	})
	return out, err
}

// authorize admits a Tender Admin, a Tenant Admin or a member of the department the Catalog code CONTRACTS resolves to,
// at any level (LLD §4.4). The Catalog is asked only of a reader who holds neither role.
func (s *Service) authorize(ctx context.Context, id identity.Identity) error {
	if id.IsTenderAdmin() || id.IsTenantAdmin() {
		return nil
	}
	d, err := s.d.Departments.SystemDepartments(ctx, id.TenantID)
	if err != nil {
		return fmt.Errorf("resolve the system departments: %w", err)
	}
	if d.Contracts == uuid.Nil || id.LevelIn(d.Contracts) == identity.LevelNone {
		return errcode.New(errcode.RoleInsufficient, "")
	}
	return nil
}

// open reads the tenant's state and gives the analytics budget to the transaction (LLD §4.3 items 2 and 3, §7.3).
func (s *Service) open(ctx context.Context, tenantID uuid.UUID) (gate, error) {
	state, found, err := s.d.States.Get(ctx, tenantID)
	switch {
	case err != nil:
		return gate{}, fmt.Errorf("read the tenant state: %w", err)
	case found && state.DeletedAt != nil:
		return gate{}, errcode.New(errcode.TenantNotFound, "")
	case !found || state.SeededAt == nil:
		return gate{}, errcode.New(errcode.ReadModelSeeding, "").WithRetryAfter(seedingRetry)
	}
	if err := s.d.Store.UseAnalyticsTimeout(ctx); err != nil {
		return gate{}, fmt.Errorf("set the analytics timeout: %w", err)
	}
	asOf := *state.SeededAt
	if state.LastAppliedAt != nil {
		asOf = *state.LastAppliedAt
	}
	return gate{generation: state.CurrentGeneration, asOf: asOf.UTC()}, nil
}

// grants asks which restricted Tenders the reader holds a grant on, in batches of at most 50 (LLD §2.4 item 3).
func (s *Service) grants(ctx context.Context, id identity.Identity, restricted []uuid.UUID) ([]uuid.UUID, error) {
	granted := []uuid.UUID{}
	for batch := range slices.Chunk(restricted, port.MaxGrantBatch) {
		got, err := s.d.ACL.GrantedTenders(ctx, id.TenantID, id.UserID, batch)
		if err != nil {
			return nil, fmt.Errorf("check grants: %w", err)
		}
		granted = append(granted, got...)
	}
	return granted, nil
}

// scopeOf names the rows whose restricted Tenders a report reads (LLD §2.5): the pipeline reads Tender rows, the hit
// rate Tender and outcome rows, the others outcome rows.
func scopeOf(name string) (port.RestrictedScope, bool) {
	switch name {
	case report.Pipeline:
		return port.RestrictedScope{Tenders: true}, true
	case report.HitRate:
		return port.RestrictedScope{Tenders: true, Outcomes: true}, true
	case report.AwardedValue, report.BidCost, report.OutcomeReasons, report.Competitors:
		return port.RestrictedScope{Outcomes: true}, true
	}
	return port.RestrictedScope{}, false
}

func (s *Service) build(ctx context.Context, tenantID uuid.UUID, g gate, req report.Request, granted []uuid.UUID) (any, error) {
	f := port.ReportFilter{Tenant: tenantID, Generation: g.generation, Granted: granted, By: req.By}
	if req.From != nil {
		f.From, f.To = *req.From, *req.To
	}
	var conv *report.Converter
	if req.BaseTotal {
		rates, err := s.d.Store.Rates(ctx, tenantID, g.generation)
		if err != nil {
			return nil, fmt.Errorf("read the exchange rates: %w", err)
		}
		conv = report.NewConverter(rates)
	}
	st := s.d.Store
	switch req.Report {
	case report.Pipeline:
		in, err := st.Pipeline(ctx, f)
		return withErr(report.BuildPipeline(req, g.asOf, in, conv), err, "pipeline")
	case report.HitRate:
		rows, err := st.HitRate(ctx, f)
		return withErr(report.BuildHitRate(req, g.asOf, rows), err, "hit rate")
	case report.AwardedValue:
		cells, err := st.AwardedValue(ctx, f)
		return withErr(report.BuildAwardedValue(req, g.asOf, cells, conv), err, "awarded value")
	case report.BidCost:
		in, err := st.BidCost(ctx, f)
		return withErr(report.BuildBidCost(req, g.asOf, in, conv), err, "bid cost")
	case report.OutcomeReasons:
		rows, err := st.OutcomeReasons(ctx, f)
		return withErr(report.BuildOutcomeReasons(req, g.asOf, rows), err, "outcome reasons")
	default:
		rows, err := st.Competitors(ctx, f)
		return withErr(report.BuildCompetitors(req, g.asOf, rows), err, "competitors")
	}
}

func withErr[T any](v T, err error, name string) (any, error) {
	if err != nil {
		return nil, fmt.Errorf("read the %s report: %w", name, err)
	}
	return v, nil
}
