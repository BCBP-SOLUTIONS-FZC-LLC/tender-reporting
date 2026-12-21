package tenant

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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port/mocks"
)

var (
	tenantID = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	start    = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	errBang  = errors.New("bang")
)

// stepClock moves by step on every read, so the 8-second budget runs out after a known number of reads.
type stepClock struct {
	at   time.Time
	step time.Duration
}

func (c *stepClock) Now() time.Time {
	now := c.at
	c.at = c.at.Add(c.step)
	return now
}

type rig struct {
	tx     *mocks.MockTransactor
	states *mocks.MockTenantStates
	rm     *mocks.MockReadModel
	svc    *Service
}

func newRig(t *testing.T, step time.Duration) *rig {
	t.Helper()
	ctrl := gomock.NewController(t)
	r := &rig{tx: mocks.NewMockTransactor(ctrl), states: mocks.NewMockTenantStates(ctrl), rm: mocks.NewMockReadModel(ctrl)}
	run := func(ctx context.Context, _ uuid.UUID, fn func(context.Context) error) error { return fn(ctx) }
	r.tx.EXPECT().RunInTenantTx(gomock.Any(), tenantID, gomock.Any()).DoAndReturn(run).AnyTimes()
	r.tx.EXPECT().RunAsDeletion(gomock.Any(), tenantID, gomock.Any()).DoAndReturn(run).AnyTimes()
	r.svc = New(r.tx, r.states, r.rm, &stepClock{at: start, step: step})
	return r
}

func TestRequestRebuildAnswersTheGenerationItWillBuild(t *testing.T) {
	r := newRig(t, time.Second)
	cutoff := start
	r.states.EXPECT().RequestRebuild(gomock.Any(), tenantID, &cutoff).Return(int32(4), true, nil)

	next, err := r.svc.RequestRebuild(t.Context(), tenantID, &cutoff)

	require.NoError(t, err)
	assert.Equal(t, int32(4), next)
}

func TestRequestRebuildOfADeletedTenantIsRefusedAndAFaultIsReturned(t *testing.T) {
	r := newRig(t, time.Second)
	r.states.EXPECT().RequestRebuild(gomock.Any(), tenantID, nil).Return(int32(0), false, nil)
	r.states.EXPECT().RequestRebuild(gomock.Any(), tenantID, nil).Return(int32(0), false, errBang)

	_, err := r.svc.RequestRebuild(t.Context(), tenantID, nil)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenantDeleted, e.Code)

	_, err = r.svc.RequestRebuild(t.Context(), tenantID, nil)
	assert.ErrorIs(t, err, errBang)
}

func TestStatusAnswersTheRowAndRefusesAnUnknownTenant(t *testing.T) {
	r := newRig(t, time.Second)
	gen := int32(2)
	row := port.TenantState{TenantID: tenantID, CurrentGeneration: 1, RebuildingGeneration: &gen}
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(row, true, nil)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{}, false, nil)
	r.states.EXPECT().Get(gomock.Any(), tenantID).Return(port.TenantState{}, false, errBang)

	got, err := r.svc.Status(t.Context(), tenantID)
	require.NoError(t, err)
	assert.Equal(t, row, got)

	_, err = r.svc.Status(t.Context(), tenantID)
	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenantNotFound, e.Code)

	_, err = r.svc.Status(t.Context(), tenantID)
	assert.ErrorIs(t, err, errBang)
}

func (r *rig) expectMarker() {
	gomock.InOrder(
		r.states.EXPECT().LockForUpdate(gomock.Any(), tenantID).Return(port.TenantGate{}, false, nil),
		r.states.EXPECT().MarkDeleted(gomock.Any(), tenantID).Return(nil),
	)
}

func TestDeleteSetsTheMarkerUnderTheExclusiveLockThenPurgesBatchesUntilNoRowIsLeft(t *testing.T) {
	r := newRig(t, time.Second)
	gomock.InOrder(
		r.states.EXPECT().LockForUpdate(gomock.Any(), tenantID).Return(port.TenantGate{}, false, nil),
		r.states.EXPECT().MarkDeleted(gomock.Any(), tenantID).Return(nil),
		r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(true, nil),
		r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(true, nil),
		r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(false, nil),
	)

	assert.NoError(t, r.svc.Delete(t.Context(), tenantID))
}

func TestDeleteStopsAfterEightSecondsWithRowsLeftAndARepeatResumes(t *testing.T) {
	// Each clock read moves 3 seconds: the start, then one read after each batch. The third batch ends past 8 seconds.
	r := newRig(t, 3*time.Second)
	r.expectMarker()
	r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(true, nil).Times(3)

	err := r.svc.Delete(t.Context(), tenantID)

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.ServiceUnavailable, e.Code)
}

func TestDeleteOfTheLastBatchFinishingPastTheBudgetStillAnswersDone(t *testing.T) {
	r := newRig(t, 20*time.Second)
	r.expectMarker()
	r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(false, nil)

	assert.NoError(t, r.svc.Delete(t.Context(), tenantID))
}

func TestDeleteReturnsAFaultOfTheMarkerOrAPurge(t *testing.T) {
	r := newRig(t, time.Second)
	r.states.EXPECT().LockForUpdate(gomock.Any(), tenantID).Return(port.TenantGate{}, false, errBang)
	assert.ErrorIs(t, r.svc.Delete(t.Context(), tenantID), errBang)

	r.states.EXPECT().LockForUpdate(gomock.Any(), tenantID).Return(port.TenantGate{}, false, nil)
	r.states.EXPECT().MarkDeleted(gomock.Any(), tenantID).Return(errBang)
	assert.ErrorIs(t, r.svc.Delete(t.Context(), tenantID), errBang)

	r.expectMarker()
	r.rm.EXPECT().Purge(gomock.Any(), tenantID, true, 1000).Return(false, errBang)
	assert.ErrorIs(t, r.svc.Delete(t.Context(), tenantID), errBang)
}
