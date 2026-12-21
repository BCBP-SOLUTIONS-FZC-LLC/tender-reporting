package report

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port/mocks"
)

var (
	tenantID  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	userID    = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
	contracts = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000c1")
	applied   = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	seeded    = time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	errBang   = errors.New("bang")
)

type rig struct {
	tx     *mocks.MockTransactor
	states *mocks.MockTenantStates
	store  *mocks.MockReportStore
	acl    *mocks.MockTenderACL
	depts  *mocks.MockDepartments
	svc    *Service
	// inTx is true while a transaction function runs, so a test can see that no peer call happens inside one.
	inTx  bool
	snaps int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ctrl := gomock.NewController(t)
	r := &rig{
		tx: mocks.NewMockTransactor(ctrl), states: mocks.NewMockTenantStates(ctrl), store: mocks.NewMockReportStore(ctrl),
		acl: mocks.NewMockTenderACL(ctrl), depts: mocks.NewMockDepartments(ctrl),
	}
	r.tx.EXPECT().RunInSnapshot(gomock.Any(), tenantID, gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			r.snaps++
			r.inTx = true
			defer func() { r.inTx = false }()
			return fn(ctx)
		}).AnyTimes()
	r.svc = New(Deps{Tx: r.tx, States: r.states, Store: r.store, ACL: r.acl, Departments: r.depts})
	return r
}

func admin() context.Context {
	return identity.With(context.Background(), identity.Identity{TenantID: tenantID, UserID: userID, Roles: []string{identity.RoleTenderAdmin}})
}

func member(level identity.Level) context.Context {
	return identity.With(context.Background(), identity.Identity{
		TenantID: tenantID, UserID: userID, Departments: map[uuid.UUID]identity.Level{contracts: level}, Roles: []string{"tender_user"},
	})
}

func (r *rig) seeded() {
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{
		TenantID: tenantID, CurrentGeneration: 4, SeededAt: &seeded, LastAppliedAt: &applied,
	}, true, nil).AnyTimes()
}

func (r *rig) timeout() { r.store.EXPECT().UseAnalyticsTimeout(gomock.Any()).Return(nil).AnyTimes() }

func hitRateRequest() domain.Request {
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	return domain.Request{Report: domain.HitRate, From: &from, To: &to, By: domain.ByAll}
}

func TestATenderAdminAndATenantAdminReadAReportWithoutTheCatalog(t *testing.T) {
	for _, role := range []string{identity.RoleTenderAdmin, identity.RoleTenantAdmin, identity.RoleTenantOwner} {
		r := newRig(t)
		r.seeded()
		r.timeout()
		r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), port.RestrictedScope{Tenders: true, Outcomes: true}).Return(nil, nil)
		r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).Return([]domain.HitRateRow{{Submitted: 3, Won: 3}}, nil)
		ctx := identity.With(context.Background(), identity.Identity{TenantID: tenantID, UserID: userID, Roles: []string{role}})

		out, err := r.svc.Report(ctx, hitRateRequest())

		require.NoError(t, err, role)
		assert.IsType(t, domain.HitRateReport{}, out)
	}
}

func TestAContractsMemberAtAnyLevelReadsAReport(t *testing.T) {
	for _, level := range []identity.Level{identity.LevelPreparator, identity.LevelReviewer, identity.LevelApprover} {
		r := newRig(t)
		r.seeded()
		r.timeout()
		r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{Contracts: contracts}, nil)
		r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
		r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).Return(nil, nil)

		_, err := r.svc.Report(member(level), hitRateRequest())

		assert.NoError(t, err, level)
	}
}

func TestAnyoneElseIsRefusedAndACatalogFailureIsPassedOn(t *testing.T) {
	r := newRig(t)
	r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{Contracts: uuid.New()}, nil)
	_, err := r.svc.Report(member(identity.LevelApprover), hitRateRequest())
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.RoleInsufficient, e.Code)

	r = newRig(t)
	r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{}, nil)
	_, err = r.svc.Report(member(identity.LevelApprover), hitRateRequest())
	e, _ = errcode.As(err)
	assert.Equal(t, errcode.RoleInsufficient, e.Code, "a Catalog that no longer knows CONTRACTS admits no member")

	r = newRig(t)
	r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))
	_, err = r.svc.Report(member(identity.LevelApprover), hitRateRequest())
	e, _ = errcode.As(err)
	assert.Equal(t, errcode.DepartmentsUnavailable, e.Code)
}

func TestAReaderWithoutAnIdentityIsAnInternalFault(t *testing.T) {
	_, err := newRig(t).svc.Report(context.Background(), hitRateRequest())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}

func TestADeletedTenantIsNotFoundBeforeAnythingElse(t *testing.T) {
	r := newRig(t)
	deleted := applied
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{DeletedAt: &deleted, SeededAt: &seeded}, true, nil)

	_, err := r.svc.Report(admin(), hitRateRequest())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenantNotFound, e.Code)
}

func TestATenantWithNoRowOrNotSeededIsSeedingAndAsksToRetryIn30Seconds(t *testing.T) {
	for name, got := range map[string]struct {
		state port.TenantState
		found bool
	}{
		"no row":     {port.TenantState{}, false},
		"not seeded": {port.TenantState{CurrentGeneration: 1}, true},
	} {
		r := newRig(t)
		r.states.EXPECT().Get(gomock.Any(), tenantID).Return(got.state, got.found, nil)

		_, err := r.svc.Report(admin(), hitRateRequest())

		e, ok := errcode.As(err)
		require.True(t, ok, name)
		assert.Equal(t, errcode.ReadModelSeeding, e.Code, name)
		assert.Equal(t, 30*time.Second, e.RetryAfter, name)
	}
}

func TestAFailedStateReadAndAFailedQueryAreReturned(t *testing.T) {
	r := newRig(t)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{}, false, errBang)
	_, err := r.svc.Report(admin(), hitRateRequest())
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, errBang)
	_, err = r.svc.Report(admin(), hitRateRequest())
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).Return(nil, errBang)
	_, err = r.svc.Report(admin(), hitRateRequest())
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.store.EXPECT().UseAnalyticsTimeout(gomock.Any()).Return(errBang)
	_, err = r.svc.Report(admin(), hitRateRequest())
	assert.ErrorIs(t, err, errBang)
}

func TestAnswerCarriesTheNewestAppliedTimeOrTheSeedingTimeWhenNoEventApplied(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).Return(nil, nil)
	out, err := r.svc.Report(admin(), hitRateRequest())
	require.NoError(t, err)
	assert.Equal(t, applied, out.(domain.HitRateReport).AsOf)

	r = newRig(t)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{CurrentGeneration: 2, SeededAt: &seeded}, true, nil)
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(2), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).Return(nil, nil)
	out, err = r.svc.Report(admin(), hitRateRequest())
	require.NoError(t, err)
	assert.Equal(t, seeded, out.(domain.HitRateReport).AsOf)
}

func TestWithNoRestrictedTenderTheReportIsReadInTheOneTransaction(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, f port.ReportFilter) ([]domain.HitRateRow, error) {
		assert.Equal(t, port.ReportFilter{
			Tenant: tenantID, Generation: 4, Granted: []uuid.UUID{},
			From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC), By: domain.ByAll,
		}, f)
		return nil, nil
	})

	_, err := r.svc.Report(admin(), hitRateRequest())

	require.NoError(t, err)
	assert.Equal(t, 1, r.snaps)
}

func TestRestrictedTendersAreCheckedInBatchesOfFiftyOutsideAnyTransactionAndTheGrantedOnesAreReadWith(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.timeout()
	restricted := make([]uuid.UUID, 120)
	for i := range restricted {
		restricted[i] = uuid.New()
	}
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(restricted, nil)
	var sizes []int
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _, _ uuid.UUID, batch []uuid.UUID) ([]uuid.UUID, error) {
			assert.False(t, r.inTx, "no peer call inside a transaction")
			sizes = append(sizes, len(batch))
			return batch[:1], nil
		}).Times(3)
	r.store.EXPECT().HitRate(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, f port.ReportFilter) ([]domain.HitRateRow, error) {
		assert.ElementsMatch(t, []uuid.UUID{restricted[0], restricted[50], restricted[100]}, f.Granted)
		return nil, nil
	})

	_, err := r.svc.Report(admin(), hitRateRequest())

	require.NoError(t, err)
	assert.Equal(t, []int{50, 50, 20}, sizes)
	assert.Equal(t, 2, r.snaps, "the figures are read in a second transaction, after the grant check")
}

func TestAFailedGrantCheckAnswersNothing(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return([]uuid.UUID{uuid.New()}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).Return(nil, errcode.New(errcode.TenderACLUnavailable, ""))

	out, err := r.svc.Report(admin(), hitRateRequest())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenderACLUnavailable, e.Code)
	assert.Nil(t, out)
}

func TestTheSecondTransactionRechecksTheTenant(t *testing.T) {
	r := newRig(t)
	deleted := applied
	gets := 0
	r.states.EXPECT().Get(gomock.Any(), tenantID).DoAndReturn(func(context.Context, uuid.UUID) (port.TenantState, bool, error) {
		gets++
		if gets == 1 {
			return port.TenantState{CurrentGeneration: 4, SeededAt: &seeded, LastAppliedAt: &applied}, true, nil
		}
		return port.TenantState{DeletedAt: &deleted}, true, nil
	}).Times(2)
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return([]uuid.UUID{uuid.New()}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).Return(nil, nil)

	_, err := r.svc.Report(admin(), hitRateRequest())

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenantNotFound, e.Code)
}

func TestEachReportReadsItsOwnQueryAndTheRestrictedScopeItNeeds(t *testing.T) {
	from, to := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		req   domain.Request
		scope port.RestrictedScope
		setup func(*rig)
		want  any
	}{
		domain.Pipeline: {
			domain.Request{Report: domain.Pipeline}, port.RestrictedScope{Tenders: true},
			func(r *rig) {
				r.store.EXPECT().Pipeline(gomock.Any(), gomock.Any()).Return(domain.PipelineInput{}, nil)
			},
			domain.PipelineReport{},
		},
		domain.AwardedValue: {
			domain.Request{Report: domain.AwardedValue, From: &from, To: &to, By: domain.BySector}, port.RestrictedScope{Outcomes: true},
			func(r *rig) { r.store.EXPECT().AwardedValue(gomock.Any(), gomock.Any()).Return(nil, nil) },
			domain.AwardedValueReport{},
		},
		domain.BidCost: {
			domain.Request{Report: domain.BidCost, From: &from, To: &to, By: domain.ByRegion}, port.RestrictedScope{Outcomes: true},
			func(r *rig) { r.store.EXPECT().BidCost(gomock.Any(), gomock.Any()).Return(domain.BidCostInput{}, nil) },
			domain.BidCostReport{},
		},
		domain.OutcomeReasons: {
			domain.Request{Report: domain.OutcomeReasons, From: &from, To: &to}, port.RestrictedScope{Outcomes: true},
			func(r *rig) { r.store.EXPECT().OutcomeReasons(gomock.Any(), gomock.Any()).Return(nil, nil) },
			domain.OutcomeReasonsReport{},
		},
		domain.Competitors: {
			domain.Request{Report: domain.Competitors, From: &from, To: &to}, port.RestrictedScope{Outcomes: true},
			func(r *rig) { r.store.EXPECT().Competitors(gomock.Any(), gomock.Any()).Return(nil, nil) },
			domain.CompetitorsReport{},
		},
	}
	for name, c := range cases {
		r := newRig(t)
		r.seeded()
		r.timeout()
		r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), c.scope).Return(nil, nil)
		c.setup(r)

		out, err := r.svc.Report(admin(), c.req)

		require.NoError(t, err, name)
		assert.IsType(t, c.want, out, name)
	}
}

func TestABaseTotalReadsTheRatesOnceAndConvertsWithThem(t *testing.T) {
	usd := "USD"
	r := newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().Rates(gomock.Any(), tenantID, int32(4)).Return(domain.Rates{BaseCurrency: &usd}, nil)
	r.store.EXPECT().Pipeline(gomock.Any(), gomock.Any()).Return(domain.PipelineInput{Cells: []domain.PipelineCell{
		{State: "active", Currency: &usd, Tenders: 3, Valued: 3, Sum: big.NewRat(300, 1)},
	}}, nil)

	out, err := r.svc.Report(admin(), domain.Request{Report: domain.Pipeline, BaseTotal: true})

	require.NoError(t, err)
	report := out.(domain.PipelineReport)
	assert.Equal(t, "300.00", report.Groups[0].BaseTotal.Value.Amount)
	assert.Equal(t, "USD", *report.BaseCurrency.Value)
}

func TestAFailedRatesReadIsReturned(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.timeout()
	r.store.EXPECT().RestrictedTenders(gomock.Any(), tenantID, int32(4), gomock.Any()).Return(nil, nil)
	r.store.EXPECT().Rates(gomock.Any(), tenantID, int32(4)).Return(domain.Rates{}, errBang)

	_, err := r.svc.Report(admin(), domain.Request{Report: domain.Pipeline, BaseTotal: true})

	assert.ErrorIs(t, err, errBang)
}

func TestAnUnknownReportIsAnInternalFaultBeforeAnyRead(t *testing.T) {
	_, err := newRig(t).svc.Report(admin(), domain.Request{Report: "funnel"})

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}
