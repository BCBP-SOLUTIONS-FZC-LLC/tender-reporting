//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"github.com/google/uuid"
)

// fakePeers is one httptest server standing in for the Tender Service (under /tender), the Workflow Engine (under
// /engine), the Tender ACL Service (under /acl) and the Catalog (under /catalog). Each answers the liveness path
// /readyz reports. The Tender export and the engine's task list answer a tenant only after a test scripted it, and 503
// for any other, so a rebuild of an unscripted tenant retries and never flips.
type fakePeers struct {
	*httptest.Server
	url string

	mu      sync.Mutex
	scripts map[uuid.UUID]rebuildScript
}

// rebuildScript is what the peers hold of one tenant: a Tender, and a ready task of its Stage.
type rebuildScript struct {
	tender, stage, task uuid.UUID
	asOf                time.Time
}

func (f *fakePeers) script(tenant uuid.UUID, s rebuildScript) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.scripts[tenant] = s
}

func (f *fakePeers) scriptOf(tenant string) (rebuildScript, bool) {
	id, err := uuid.Parse(tenant)
	if err != nil {
		return rebuildScript{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.scripts[id]
	return s, ok
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// asSystemCaller refuses a call that does not carry the system caller's identity (LLD §4.1 item 3).
func asSystemCaller(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("x-user-id") != "iam-system" || r.Header.Get("x-tenant-roles") != "iam-system" {
		http.Error(w, "not the system caller", http.StatusUnauthorized)
		return false
	}
	return true
}

func startPeers() *fakePeers {
	f := &fakePeers{scripts: map[uuid.UUID]rebuildScript{}}
	mux := http.NewServeMux()
	for _, peer := range []string{"tender", "engine", "acl", "catalog"} {
		mux.HandleFunc("GET /"+peer+"/healthz", func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, map[string]string{"status": "ok"})
		})
	}
	mux.HandleFunc("GET /tender/api/v1/internal/tenants/{tenant}/reporting-export", func(w http.ResponseWriter, r *http.Request) {
		s, ok := f.scriptOf(r.PathValue("tenant"))
		if !asSystemCaller(w, r) {
			return
		}
		if !ok {
			http.Error(w, "unscripted tenant", http.StatusServiceUnavailable)
			return
		}
		kind := r.URL.Query().Get("kind")
		items := []any{}
		switch kind {
		case "tender":
			items = append(items, map[string]any{
				"tender_id": s.tender, "chain_seq": 3, "state": "active", "state_changed_at": s.asOf, "received_at": s.asOf,
				"restricted": false, "shared_department_ids": []uuid.UUID{}, "departments_version": 1,
			})
		case "exchange_rates":
			items = append(items, map[string]any{"base_currency": nil, "rates": []any{}, "settings_version": 0})
		}
		writeJSON(w, map[string]any{"kind": kind, "as_of": s.asOf, "items": items, "next_cursor": nil})
	})
	mux.HandleFunc("GET /engine/api/v1/internal/tasks", func(w http.ResponseWriter, r *http.Request) {
		s, ok := f.scriptOf(r.URL.Query().Get("tenant_id"))
		if !asSystemCaller(w, r) {
			return
		}
		if !ok {
			http.Error(w, "unscripted tenant", http.StatusServiceUnavailable)
			return
		}
		items := []any{}
		if r.URL.Query().Get("status") == "READY" {
			items = append(items, map[string]any{
				"id": s.task, "subject_id": s.tender.String(), "business_key": s.stage.String(), "node_key": "prepare",
				"department_id": uuid.New(), "status": "READY", "assignments": []any{},
			})
		}
		writeJSON(w, map[string]any{"items": items, "next_cursor": nil})
	})
	f.Server = httptest.NewServer(mux)
	f.url = f.Server.URL
	return f
}

func (f *fakePeers) close() { f.Close() }
