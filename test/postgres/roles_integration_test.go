//go:build integration

package postgres_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var allPrivileges = []string{"SELECT", "INSERT", "UPDATE", "DELETE", "TRUNCATE", "REFERENCES", "TRIGGER"}

func TestEachRoleHoldsExactlyItsPrivilegesOnEveryTable(t *testing.T) {
	readModel := []string{"rm_tender", "rm_deliverable", "rm_section", "rm_record", "rm_outcome", "rm_task", "rm_exchange_rates"}
	grants := map[string]map[string][]string{}
	add := func(role string, tables []string, privileges ...string) {
		if grants[role] == nil {
			grants[role] = map[string][]string{}
		}
		for _, table := range tables {
			grants[role][table] = privileges
		}
	}
	add("tr_app", readModel, "SELECT")
	add("tr_app", []string{"tenant_state"}, "SELECT", "INSERT", "UPDATE")
	add("tr_worker", append([]string{"tenant_state"}, readModel...), "SELECT", "INSERT", "UPDATE", "DELETE")
	add("tr_worker", []string{"processed_events"}, "SELECT", "INSERT", "DELETE")
	add("tr_tenant_delete", readModel, "SELECT", "DELETE")
	add("tr_tenant_delete", []string{"tenant_state"}, "SELECT", "INSERT", "UPDATE")
	add("tr_system", []string{"tenant_state"}, "SELECT", "UPDATE")
	conn := admin(t)

	for _, role := range []string{"tr_app", "tr_worker", "tr_tenant_delete", "tr_system", "tr_migrator"} {
		for _, table := range append([]string{"processed_events"}, serviceTables...) {
			want := grants[role][table]
			for _, privilege := range allPrivileges {
				var has bool
				require.NoError(t, conn.QueryRow(context.Background(), `SELECT has_table_privilege($1, 'public.' || $2, $3)`, role, table, privilege).Scan(&has))
				assert.Equal(t, contains(want, privilege), has, "%s %s on %s", role, privilege, table)
			}
		}
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestRoleAttributesFollowTheDesign(t *testing.T) {
	want := []struct {
		role                        string
		login, bypassRLS, superuser bool
	}{
		{"tr_migrator", true, false, false}, {"tr_app", true, false, false}, {"tr_worker", true, false, false},
		{"tr_system", false, true, false}, {"tr_tenant_delete", false, false, false},
	}
	for _, w := range want {
		var login, bypass, super bool
		require.NoError(t, admin(t).QueryRow(context.Background(),
			`SELECT rolcanlogin, rolbypassrls, rolsuper FROM pg_roles WHERE rolname = $1`, w.role).Scan(&login, &bypass, &super))
		assert.Equal(t, w.login, login, w.role+" login")
		assert.Equal(t, w.bypassRLS, bypass, w.role+" bypassrls")
		assert.Equal(t, w.superuser, super, w.role+" superuser")
	}
}

func TestTheAPIRoleReachesTheDeletionRoleOnlyByTakingIt(t *testing.T) {
	var inherit, set bool
	require.NoError(t, admin(t).QueryRow(context.Background(), `
		SELECT m.inherit_option, m.set_option FROM pg_auth_members m
		WHERE m.roleid = 'tr_tenant_delete'::regrole AND m.member = 'tr_app'::regrole`).Scan(&inherit, &set))
	assert.False(t, inherit, "tr_app must not inherit the deletion privileges")
	assert.True(t, set, "tr_app may SET ROLE to it")

	var members int
	require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT count(*) FROM pg_auth_members WHERE roleid = 'tr_tenant_delete'::regrole`).Scan(&members))
	assert.Equal(t, 1, members, "no other role may take the deletion role")
}

func TestTheTwoFunctionsAreSecurityDefinerOfTheSystemRoleAndRunnableByTheWorkerOnly(t *testing.T) {
	for _, fn := range []string{"claim_rebuild_requests", "reporting_gauges"} {
		var owner string
		var definer bool
		require.NoError(t, admin(t).QueryRow(context.Background(), `
			SELECT pg_get_userbyid(p.proowner), p.prosecdef FROM pg_proc p WHERE p.proname = $1`, fn).Scan(&owner, &definer))
		assert.Equal(t, "tr_system", owner, fn)
		assert.True(t, definer, fn)

		for role, want := range map[string]bool{"tr_worker": true, "tr_app": false, "tr_tenant_delete": false, "tr_migrator": false} {
			var has bool
			require.NoError(t, admin(t).QueryRow(context.Background(), `
				SELECT has_function_privilege($1, p.oid, 'EXECUTE') FROM pg_proc p WHERE p.proname = $2`, role, fn).Scan(&has))
			assert.Equal(t, want, has, "%s execute %s", role, fn)
		}
	}
}
