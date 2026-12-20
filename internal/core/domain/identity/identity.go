// Package identity holds the caller of one request, as the gateway or the mesh asserted it (LLD §4.1).
package identity

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// SystemUser is the x-user-id and x-tenant-roles value of a mesh caller (LLD §4.1 item 3).
const SystemUser = "iam-system"

const (
	RoleTenderAdmin = "tender_admin"
	RoleTenantAdmin = "tenant_admin"
	RoleTenantOwner = "tenant_owner"
)

type Level int

const (
	LevelNone Level = iota
	LevelPreparator
	LevelReviewer
	LevelApprover
)

var levelNames = map[string]Level{
	"preparator": LevelPreparator,
	"reviewer":   LevelReviewer,
	"approver":   LevelApprover,
}

// String names the level as x-departments does; LevelNone is empty.
func (l Level) String() string {
	for name, v := range levelNames {
		if v == l {
			return name
		}
	}
	return ""
}

func ParseLevel(s string) Level {
	return levelNames[s]
}

type Identity struct {
	TenantID      uuid.UUID
	UserID        uuid.UUID
	System        bool
	Departments   map[uuid.UUID]Level
	Roles         []string
	RequestID     string
	CorrelationID string
}

func (i Identity) HasRole(role string) bool {
	return slices.Contains(i.Roles, role)
}

// IsTenderAdmin holds `tender_admin` (LLD §4.1 item 2).
func (i Identity) IsTenderAdmin() bool {
	return i.HasRole(RoleTenderAdmin)
}

// IsTenantAdmin holds `tenant_admin` or `tenant_owner` (LLD §4.1 item 2).
func (i Identity) IsTenantAdmin() bool {
	return i.HasRole(RoleTenantAdmin) || i.HasRole(RoleTenantOwner)
}

func (i Identity) LevelIn(department uuid.UUID) Level {
	return i.Departments[department]
}

// ParseDepartments reads x-departments as a list of `<uuid>:<level>`. An entry that is malformed is ignored, and a
// department listed twice keeps its highest level (LLD §4.1 item 1).
func ParseDepartments(header string) map[uuid.UUID]Level {
	out := map[uuid.UUID]Level{}
	for _, entry := range ParseList(header) {
		id, level, ok := strings.Cut(entry, ":")
		if !ok {
			continue
		}
		dep, err := uuid.Parse(id)
		lvl := ParseLevel(level)
		if err != nil || lvl == LevelNone {
			continue
		}
		if lvl > out[dep] {
			out[dep] = lvl
		}
	}
	return out
}

// FormatDepartments writes departments as x-departments does, in order, so ParseDepartments reads them back.
func FormatDepartments(departments map[uuid.UUID]Level) string {
	parts := make([]string, 0, len(departments))
	for dept, level := range departments {
		parts = append(parts, dept.String()+":"+level.String())
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// ParseList splits a comma-separated header, dropping empty entries.
func ParseList(header string) []string {
	var out []string
	for _, v := range strings.Split(header, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

type contextKey struct{}

func With(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, contextKey{}, id)
}

func From(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(contextKey{}).(Identity)
	return id, ok
}
