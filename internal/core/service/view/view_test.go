package view

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port/mocks"
)

var (
	tenantID  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	userID    = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
	tenderID  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	deptID    = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000d1")
	tenderBD  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000c2")
	applied   = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	seeded    = time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	errBang   = errors.New("bang")
	generaton = int32(4)
)

type rig struct {
	t      *testing.T
	tx     *mocks.MockTransactor
	states *mocks.MockTenantStates
	store  *mocks.MockViewStore
	acl    *mocks.MockTenderACL
	depts  *mocks.MockDepartments
	engine *mocks.MockReaderTasks
	svc    *Service
	// inTx is true while a transaction function runs, so a peer call inside one fails the test.
	inTx  bool
	snaps int
}

func newRig(t *testing.T) *rig {
	t.Helper()
	ctrl := gomock.NewController(t)
	r := &rig{
		t: t, tx: mocks.NewMockTransactor(ctrl), states: mocks.NewMockTenantStates(ctrl), store: mocks.NewMockViewStore(ctrl),
		acl: mocks.NewMockTenderACL(ctrl), depts: mocks.NewMockDepartments(ctrl), engine: mocks.NewMockReaderTasks(ctrl),
	}
	r.tx.EXPECT().RunInSnapshot(gomock.Any(), tenantID, gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error {
			r.snaps++
			r.inTx = true
			defer func() { r.inTx = false }()
			return fn(ctx)
		}).AnyTimes()
	r.svc = New(Deps{Tx: r.tx, States: r.states, Store: r.store, ACL: r.acl, Departments: r.depts, Engine: r.engine})
	return r
}

// outside fails the test when a peer is called inside a transaction (LLD §7.3).
func (r *rig) outside() { assert.False(r.t, r.inTx, "a peer call inside a transaction") }

func (r *rig) seeded() {
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{
		TenantID: tenantID, CurrentGeneration: generaton, SeededAt: &seeded, LastAppliedAt: &applied,
	}, true, nil).AnyTimes()
}

func reader(roles []string, departments map[uuid.UUID]identity.Level) context.Context {
	return identity.With(context.Background(), identity.Identity{TenantID: tenantID, UserID: userID, Roles: roles, Departments: departments})
}

func admin() context.Context { return reader([]string{identity.RoleTenderAdmin}, nil) }

func member(departments map[uuid.UUID]identity.Level) context.Context {
	return reader([]string{"tender_user"}, departments)
}

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	return e.Code
}

func TestAReaderWithoutAnIdentityIsAnInternalFault(t *testing.T) {
	r := newRig(t)

	_, err := r.svc.Progress(context.Background(), tenderID)
	assert.Equal(t, errcode.InternalError, codeOf(t, err))

	_, err = r.svc.Workload(context.Background(), domain.WorkloadRequest{Limit: 50})
	assert.Equal(t, errcode.InternalError, codeOf(t, err))
}

func TestATenantWhoseDeletionHasRunIsNotFoundBeforeAnythingElse(t *testing.T) {
	r := newRig(t)
	deleted := applied
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{TenantID: tenantID, CurrentGeneration: 1, SeededAt: &seeded, DeletedAt: &deleted}, true, nil).AnyTimes()

	_, err := r.svc.Progress(admin(), tenderID)
	assert.Equal(t, errcode.TenantNotFound, codeOf(t, err))

	_, err = r.svc.Workload(member(nil), domain.WorkloadRequest{Limit: 50})
	assert.Equal(t, errcode.TenantNotFound, codeOf(t, err), "the engine is not asked")
}

func TestATenantStillBeingSeededAnswersSeedingWithRetryAfter(t *testing.T) {
	for name, state := range map[string]struct {
		state port.TenantState
		found bool
	}{
		"no row":       {found: false},
		"not seeded":   {state: port.TenantState{TenantID: tenantID, CurrentGeneration: 1}, found: true},
		"empty row":    {state: port.TenantState{}, found: true},
		"seeding only": {state: port.TenantState{TenantID: tenantID, CurrentGeneration: 1, LastAppliedAt: &applied}, found: true},
	} {
		r := newRig(t)
		r.states.EXPECT().Get(gomock.Any(), tenantID).Return(state.state, state.found, nil).AnyTimes()

		_, err := r.svc.Progress(admin(), tenderID)
		e, ok := errcode.As(err)
		require.True(t, ok, name)
		assert.Equal(t, errcode.ReadModelSeeding, e.Code, name)
		assert.Equal(t, 30*time.Second, e.RetryAfter, name)

		_, err = r.svc.Workload(member(nil), domain.WorkloadRequest{Limit: 50})
		assert.Equal(t, errcode.ReadModelSeeding, codeOf(t, err), name)
	}
}

func TestATenantStateThatCannotBeReadIsPassedOn(t *testing.T) {
	r := newRig(t)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{}, false, errBang).AnyTimes()

	_, err := r.svc.Progress(admin(), tenderID)

	assert.ErrorIs(t, err, errBang)
}

func TestAnAnswerCarriesTheNewestEventAppliedOrTheSeedingTimeWhenNoneHas(t *testing.T) {
	r := newRig(t)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{TenantID: tenantID, CurrentGeneration: generaton, SeededAt: &seeded}, true, nil)
	r.store.EXPECT().TenderStanding(gomock.Any(), tenantID, generaton, tenderID, userID, gomock.Any()).Return(port.TenderStanding{Found: true}, nil)
	r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return([]domain.ProgressDeliverable{}, nil)

	got, err := r.svc.Progress(admin(), tenderID)

	require.NoError(t, err)
	assert.Equal(t, seeded, got.AsOf)
}

func TestTheGrantCheckRunsInBatchesOfFiftyOutsideAnyTransactionAndFailsClosed(t *testing.T) {
	r := newRig(t)
	r.seeded()
	hidden := make([]uuid.UUID, 120)
	for i := range hidden {
		hidden[i] = uuid.New()
	}
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(hidden, nil)
	var sizes []int
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _, _ uuid.UUID, batch []uuid.UUID) ([]uuid.UUID, error) {
			r.outside()
			sizes = append(sizes, len(batch))
			if len(sizes) == 3 {
				return nil, errcode.New(errcode.TenderACLUnavailable, "")
			}
			return nil, nil
		}).Times(3)

	_, err := r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})

	assert.Equal(t, errcode.TenderACLUnavailable, codeOf(t, err), "a failed batch shows nothing restricted")
	assert.Equal(t, []int{50, 50, 20}, sizes)
}
