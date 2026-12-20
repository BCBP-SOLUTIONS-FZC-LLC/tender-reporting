package identity

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestParseDepartmentsReadsUUIDAndLevelAndIgnoresMalformedEntries(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	header := a.String() + ":reviewer, " + b.String() + ":approver,not-a-uuid:reviewer," + b.String() + ":boss,nocolon,,"

	got := ParseDepartments(header)

	assert.Equal(t, map[uuid.UUID]Level{a: LevelReviewer, b: LevelApprover}, got)
}

func TestParseDepartmentsKeepsTheHighestLevelOfARepeatedDepartment(t *testing.T) {
	a := uuid.New()

	got := ParseDepartments(a.String() + ":approver," + a.String() + ":preparator")

	assert.Equal(t, LevelApprover, got[a])
}

func TestAbsentOrEmptyDepartmentsMeanNone(t *testing.T) {
	assert.Empty(t, ParseDepartments(""))
}

func TestFormatDepartmentsRoundTrips(t *testing.T) {
	in := map[uuid.UUID]Level{uuid.New(): LevelPreparator, uuid.New(): LevelApprover}

	assert.Equal(t, in, ParseDepartments(FormatDepartments(in)))
}

func TestLevelNamesAndParsing(t *testing.T) {
	assert.Equal(t, "reviewer", LevelReviewer.String())
	assert.Equal(t, "", LevelNone.String())
	assert.Equal(t, LevelApprover, ParseLevel("approver"))
	assert.Equal(t, LevelNone, ParseLevel("x"))
}

func TestRolesDecideTenderAndTenantAdmin(t *testing.T) {
	assert.True(t, Identity{Roles: []string{RoleTenderAdmin}}.IsTenderAdmin())
	assert.False(t, Identity{Roles: []string{RoleTenantAdmin}}.IsTenderAdmin())
	assert.True(t, Identity{Roles: []string{RoleTenantAdmin}}.IsTenantAdmin())
	assert.True(t, Identity{Roles: []string{RoleTenantOwner}}.IsTenantAdmin())
	assert.False(t, Identity{Roles: []string{"member"}}.IsTenantAdmin())
}

func TestLevelInReadsTheDepartmentMap(t *testing.T) {
	d := uuid.New()
	id := Identity{Departments: map[uuid.UUID]Level{d: LevelReviewer}}

	assert.Equal(t, LevelReviewer, id.LevelIn(d))
	assert.Equal(t, LevelNone, id.LevelIn(uuid.New()))
}

func TestIdentityTravelsInTheContext(t *testing.T) {
	_, ok := From(context.Background())
	assert.False(t, ok)

	want := Identity{TenantID: uuid.New(), Roles: []string{"a"}}
	got, ok := From(With(context.Background(), want))

	assert.True(t, ok)
	assert.Equal(t, want.TenantID, got.TenantID)
}

func TestParseListDropsEmptyEntries(t *testing.T) {
	assert.Equal(t, []string{"a", "b"}, ParseList(" a, ,b,"))
}
