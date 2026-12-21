package ingest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port/mocks"
)

var (
	tenant  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	tender  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	evTime  = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	now     = evTime.Add(4 * time.Second)
	cmdA    = readmodel.TenderRestricted{TenderID: tender}
	cmdB    = readmodel.TenderReceived{TenderID: tender, ReceivedAt: evTime}
	errBang = errors.New("bang")
)

type fixedClock struct{}

func (fixedClock) Now() time.Time { return now }

type harness struct {
	rm      *mocks.MockReadModel
	metrics *mocks.MockMetrics
	svc     *Service
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	h := &harness{rm: mocks.NewMockReadModel(ctrl), metrics: mocks.NewMockMetrics(ctrl)}
	h.svc = New(h.rm, h.metrics, fixedClock{})
	return h
}

func ptr[T any](v T) *T { return &v }

func TestApplyWritesToTheCurrentGenerationAndRaisesLastApplied(t *testing.T) {
	h := newHarness(t)
	gomock.InOrder(
		h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 3}, true, nil),
		h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(3), cmdA).Return(nil),
		h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(3), cmdB).Return(nil),
		h.rm.EXPECT().RaiseLastApplied(gomock.Any(), tenant, evTime).Return(nil),
		h.metrics.EXPECT().EventApplyLag("tender-reporting-q", 4*time.Second),
	)

	err := h.svc.Apply(t.Context(), tenant, readmodel.StreamTender, evTime, []readmodel.Command{cmdA, cmdB})

	require.NoError(t, err)
}

func TestApplyDuringARebuildWritesBothGenerationsAndStillRaisesOnce(t *testing.T) {
	h := newHarness(t)
	gomock.InOrder(
		h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 3, RebuildingGeneration: ptr(int32(4))}, true, nil),
		h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(3), cmdA).Return(nil),
		h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(4), cmdA).Return(nil),
		h.rm.EXPECT().RaiseLastApplied(gomock.Any(), tenant, evTime).Return(nil),
		h.metrics.EXPECT().EventApplyLag("wf-workflow-reporting-q", 4*time.Second),
	)

	err := h.svc.Apply(t.Context(), tenant, readmodel.StreamWorkflow, evTime, []readmodel.Command{cmdA})

	require.NoError(t, err)
}

func TestApplyFirstEventOfAnUnknownTenantRequestsARebuildThenApplies(t *testing.T) {
	h := newHarness(t)
	gomock.InOrder(
		h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, nil),
		h.rm.EXPECT().RequestFirstRebuild(gomock.Any(), tenant).Return(nil),
		h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 1}, true, nil),
		h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(1), cmdA).Return(nil),
		h.rm.EXPECT().RaiseLastApplied(gomock.Any(), tenant, evTime).Return(nil),
		h.metrics.EXPECT().EventApplyLag(gomock.Any(), gomock.Any()),
	)

	err := h.svc.Apply(t.Context(), tenant, readmodel.StreamTender, evTime, []readmodel.Command{cmdA})

	require.NoError(t, err)
}

func TestApplyFailsWhenTheRowIsStillMissingAfterTheFirstEventInsertedIt(t *testing.T) {
	h := newHarness(t)
	h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, nil).Times(2)
	h.rm.EXPECT().RequestFirstRebuild(gomock.Any(), tenant).Return(nil)

	err := h.svc.Apply(t.Context(), tenant, readmodel.StreamTender, evTime, []readmodel.Command{cmdA})

	assert.ErrorContains(t, err, "tenant_state row")
}

func TestApplyDropsEventsOfADeletedTenant(t *testing.T) {
	h := newHarness(t)
	deleted := evTime.Add(-time.Hour)
	h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 1, DeletedAt: &deleted}, true, nil)
	h.metrics.EXPECT().EventDropped("deleted_tenant")

	err := h.svc.Apply(t.Context(), tenant, readmodel.StreamTender, evTime, []readmodel.Command{cmdA})

	assert.ErrorIs(t, err, ErrTenantDeleted)
}

func TestApplyDropsATenderEventBeforeTheRestoreCutoffButNotAtItOrTheEngine(t *testing.T) {
	cases := []struct {
		name    string
		stream  readmodel.Stream
		cutoff  time.Time
		applied bool
	}{
		{"tender before", readmodel.StreamTender, evTime.Add(time.Second), false},
		{"tender at", readmodel.StreamTender, evTime, true},
		{"tender after", readmodel.StreamTender, evTime.Add(-time.Second), true},
		{"engine before", readmodel.StreamWorkflow, evTime.Add(time.Second), true},
	}
	for _, c := range cases {
		h := newHarness(t)
		h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 1, RestoreCutoff: &c.cutoff}, true, nil)
		if c.applied {
			h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(1), cmdA).Return(nil)
			h.rm.EXPECT().RaiseLastApplied(gomock.Any(), tenant, evTime).Return(nil)
			h.metrics.EXPECT().EventApplyLag(gomock.Any(), gomock.Any())
		} else {
			h.metrics.EXPECT().EventDropped("cutoff")
		}

		err := h.svc.Apply(t.Context(), tenant, c.stream, evTime, []readmodel.Command{cmdA})

		assert.NoError(t, err, c.name)
	}
}

func TestApplyReturnsTheFirstStoreFailure(t *testing.T) {
	steps := map[string]func(h *harness){
		"lock": func(h *harness) {
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, errBang)
		},
		"first rebuild request": func(h *harness) {
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, nil)
			h.rm.EXPECT().RequestFirstRebuild(gomock.Any(), tenant).Return(errBang)
		},
		"second lock": func(h *harness) {
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, nil)
			h.rm.EXPECT().RequestFirstRebuild(gomock.Any(), tenant).Return(nil)
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{}, false, errBang)
		},
		"apply": func(h *harness) {
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 1}, true, nil)
			h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(1), cmdA).Return(errBang)
		},
		"raise": func(h *harness) {
			h.rm.EXPECT().LockTenant(gomock.Any(), tenant).Return(port.TenantGate{CurrentGeneration: 1}, true, nil)
			h.rm.EXPECT().Apply(gomock.Any(), tenant, int32(1), cmdA).Return(nil)
			h.rm.EXPECT().RaiseLastApplied(gomock.Any(), tenant, evTime).Return(errBang)
		},
	}
	for name, arrange := range steps {
		h := newHarness(t)
		arrange(h)

		err := h.svc.Apply(context.Background(), tenant, readmodel.StreamTender, evTime, []readmodel.Command{cmdA})

		assert.ErrorIs(t, err, errBang, name)
	}
}
