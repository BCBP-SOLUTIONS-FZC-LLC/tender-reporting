package view

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func oneDeliverable() []domain.ProgressDeliverable {
	key := "scope"
	return []domain.ProgressDeliverable{{DeliverableID: uuid.New(), DeliverableKey: &key, State: "in_progress", Sections: []domain.ProgressSection{}}}
}

// standing sets what the read model says of the reader's standing, with the departments the reader sent.
func (r *rig) standing(st port.TenderStanding, departments ...uuid.UUID) *gomock.Call {
	return r.store.EXPECT().TenderStanding(gomock.Any(), tenantID, generaton, tenderID, userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ uuid.UUID, _ int32, _, _ uuid.UUID, got []uuid.UUID) (port.TenderStanding, error) {
			assert.ElementsMatch(r.t, departments, got)
			return st, nil
		})
}

func TestARoleThatSeesTheWholeTenantHasStandingOnAnOrdinaryTenderWithoutTheCatalog(t *testing.T) {
	for _, role := range []string{identity.RoleTenderAdmin, identity.RoleTenantAdmin, identity.RoleTenantOwner} {
		r := newRig(t)
		r.seeded()
		deliverables := oneDeliverable()
		r.standing(port.TenderStanding{Found: true})
		r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return(deliverables, nil)

		got, err := r.svc.Progress(reader([]string{role}, nil), tenderID)

		require.NoError(t, err, role)
		assert.Equal(t, tenderID, got.TenderID)
		assert.Equal(t, applied, got.AsOf)
		assert.Equal(t, deliverables, got.Deliverables)
		assert.Equal(t, 1, r.snaps, "one transaction reads the standing and the view")
	}
}

func TestADepartmentOrAnOpenTaskGivesStandingWithoutTheCatalog(t *testing.T) {
	for name, st := range map[string]port.TenderStanding{
		"department": {Found: true, ByDepartment: true},
		"open task":  {Found: true, ByOpenTask: true},
	} {
		r := newRig(t)
		r.seeded()
		r.standing(st, deptID)
		r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return(oneDeliverable(), nil)

		_, err := r.svc.Progress(member(map[uuid.UUID]identity.Level{deptID: identity.LevelPreparator}), tenderID)

		assert.NoError(t, err, name)
	}
}

func TestATenderBDMemberOfAnyLevelHasStandingOnAnOrdinaryTender(t *testing.T) {
	for _, level := range []identity.Level{identity.LevelPreparator, identity.LevelReviewer, identity.LevelApprover} {
		r := newRig(t)
		r.seeded()
		r.standing(port.TenderStanding{Found: true}, tenderBD).Times(2)
		r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).DoAndReturn(func(context.Context, uuid.UUID) (port.SystemDepartments, error) {
			r.outside()
			return port.SystemDepartments{TenderBD: tenderBD}, nil
		})
		r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return(oneDeliverable(), nil)

		_, err := r.svc.Progress(member(map[uuid.UUID]identity.Level{tenderBD: level}), tenderID)

		assert.NoError(t, err, level)
		assert.Equal(t, 2, r.snaps, "the Catalog is asked between two transactions")
	}
}

func TestAReaderWhoIsNoTenderBDMemberHasNoStandingAndSeesTenderNotFound(t *testing.T) {
	for name, depts := range map[string]port.SystemDepartments{
		"another department":    {TenderBD: uuid.New()},
		"code no longer known":  {},
		"only the other system": {Contracts: deptID},
	} {
		r := newRig(t)
		r.seeded()
		r.standing(port.TenderStanding{Found: true}, deptID).Times(2)
		r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(depts, nil)

		_, err := r.svc.Progress(member(map[uuid.UUID]identity.Level{deptID: identity.LevelApprover}), tenderID)

		assert.Equal(t, errcode.TenderNotFound, codeOf(t, err), name)
	}
}

func TestACatalogThatFailsAnswersDepartmentsUnavailableAndOneThatIsNotNeededIsNotAsked(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true}, deptID)
	r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{}, errcode.New(errcode.DepartmentsUnavailable, ""))

	_, err := r.svc.Progress(member(map[uuid.UUID]identity.Level{deptID: identity.LevelApprover}), tenderID)
	assert.Equal(t, errcode.DepartmentsUnavailable, codeOf(t, err))

	r = newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true})
	_, err = r.svc.Progress(member(nil), tenderID)
	assert.Equal(t, errcode.TenderNotFound, codeOf(t, err), "a reader of no department cannot be a Tender/BD member, so the Catalog is not asked")
}

func TestAnUnknownTenderIsNotFoundForEveryReader(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{})

	_, err := r.svc.Progress(admin(), tenderID)

	assert.Equal(t, errcode.TenderNotFound, codeOf(t, err))
}

func TestARestrictedTenderNeedsAViewGrantWhateverTheReadersRoleOrDepartments(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true, Restricted: true, ByDepartment: true, ByOpenTask: true}).Times(2)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, []uuid.UUID{tenderID}).DoAndReturn(
		func(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) ([]uuid.UUID, error) {
			r.outside()
			return []uuid.UUID{tenderID}, nil
		})
	r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return(oneDeliverable(), nil)

	got, err := r.svc.Progress(admin(), tenderID)

	require.NoError(t, err)
	assert.Len(t, got.Deliverables, 1)
	assert.Equal(t, 2, r.snaps)
}

func TestARestrictedTenderWithoutAGrantIsNotFoundAndAFailedCheckShowsNothing(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true, Restricted: true, ByDepartment: true}).Times(2)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, []uuid.UUID{tenderID}).Return(nil, nil)

	_, err := r.svc.Progress(admin(), tenderID)
	assert.Equal(t, errcode.TenderNotFound, codeOf(t, err))

	r = newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true, Restricted: true})
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, []uuid.UUID{tenderID}).Return(nil, errcode.New(errcode.TenderACLUnavailable, ""))
	_, err = r.svc.Progress(admin(), tenderID)
	assert.Equal(t, errcode.TenderACLUnavailable, codeOf(t, err))
}

func TestATenderRestrictedWhileTheCatalogWasAskedIsThenCheckedAgainstTheGrants(t *testing.T) {
	r := newRig(t)
	r.seeded()
	gomock.InOrder(
		r.standing(port.TenderStanding{Found: true}, tenderBD),
		r.standing(port.TenderStanding{Found: true, Restricted: true}, tenderBD),
		r.standing(port.TenderStanding{Found: true, Restricted: true}, tenderBD),
	)
	r.depts.EXPECT().SystemDepartments(gomock.Any(), tenantID).Return(port.SystemDepartments{TenderBD: tenderBD}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, []uuid.UUID{tenderID}).Return(nil, nil)

	_, err := r.svc.Progress(member(map[uuid.UUID]identity.Level{tenderBD: identity.LevelPreparator}), tenderID)

	assert.Equal(t, errcode.TenderNotFound, codeOf(t, err), "the Tender/BD standing does not reach a restricted Tender")
	assert.Equal(t, 3, r.snaps)
}

func TestAStoreFailureIsPassedOnWhereverItHappens(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.store.EXPECT().TenderStanding(gomock.Any(), tenantID, generaton, tenderID, userID, gomock.Any()).Return(port.TenderStanding{}, errBang)
	_, err := r.svc.Progress(admin(), tenderID)
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.standing(port.TenderStanding{Found: true})
	r.store.EXPECT().Progress(gomock.Any(), tenantID, generaton, tenderID).Return(nil, errBang)
	_, err = r.svc.Progress(admin(), tenderID)
	assert.ErrorIs(t, err, errBang)
}
