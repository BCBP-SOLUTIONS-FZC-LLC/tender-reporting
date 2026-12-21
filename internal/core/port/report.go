package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
)

// MaxGrantBatch is the most Tender and user pairs one TAC-5 call checks (LLD §2.4 item 3).
const MaxGrantBatch = 50

// ReportFilter is what every report query is given. Granted lists the restricted Tenders the reader holds a grant on;
// every other restricted Tender, and every restricted outcome row, stays out of a report (LLD §2.4 item 5).
type ReportFilter struct {
	Tenant     uuid.UUID
	Generation int32
	Granted    []uuid.UUID
	// From and To are UTC dates, both inclusive.
	From, To time.Time
	By       string
}

// RestrictedScope names the rows whose restricted Tenders a report reads: the Tender rows, the outcome rows, or both.
type RestrictedScope struct {
	Tenders, Outcomes bool
}

// ReportStore reads the aggregates of the six reports from the current generation, inside the transaction of the
// context (LLD §4.3 item 1, §4.4).
type ReportStore interface {
	// UseAnalyticsTimeout gives the transaction the 15 second statement budget of an analytics query (LLD §7.3).
	UseAnalyticsTimeout(ctx context.Context) error
	// RestrictedTenders lists the restricted Tenders of the scope.
	RestrictedTenders(ctx context.Context, tenantID uuid.UUID, generation int32, scope RestrictedScope) ([]uuid.UUID, error)
	Pipeline(ctx context.Context, f ReportFilter) (report.PipelineInput, error)
	HitRate(ctx context.Context, f ReportFilter) ([]report.HitRateRow, error)
	AwardedValue(ctx context.Context, f ReportFilter) ([]report.ValueCell, error)
	BidCost(ctx context.Context, f ReportFilter) (report.BidCostInput, error)
	OutcomeReasons(ctx context.Context, f ReportFilter) ([]report.ReasonRow, error)
	Competitors(ctx context.Context, f ReportFilter) ([]report.CompetitorRow, error)
	// Rates reads the tenant's base currency and exchange rates; a generation with no row has no base currency.
	Rates(ctx context.Context, tenantID uuid.UUID, generation int32) (report.Rates, error)
}

// TenderACL checks grants through the Tender ACL Service's TAC-5 (LLD §2.4 item 3).
type TenderACL interface {
	// GrantedTenders answers which of the Tenders, at most MaxGrantBatch, the user holds a grant on at view level or
	// above. Any failure is TENDER_ACL_UNAVAILABLE, so nothing restricted is shown.
	GrantedTenders(ctx context.Context, tenantID, userID uuid.UUID, tenders []uuid.UUID) ([]uuid.UUID, error)
}

// SystemDepartments are the ids the Catalog codes TENDER_BD and CONTRACTS resolve to; an id is the nil UUID when the
// Catalog no longer knows the code (LLD §2.4 item 2).
type SystemDepartments struct {
	TenderBD  uuid.UUID
	Contracts uuid.UUID
}

// Departments resolves the system departments, cached for 600 seconds with 24 hours of stale-if-error (LLD §7.2).
type Departments interface {
	SystemDepartments(ctx context.Context, tenantID uuid.UUID) (SystemDepartments, error)
}
