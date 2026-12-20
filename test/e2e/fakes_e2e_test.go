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
	// granted are the Tenders the ACL fake gives a view grant on; checked are those it was asked about.
	granted map[uuid.UUID]bool
	checked []uuid.UUID
	// readerTasks are the tasks the engine fake lists for a reader's own task list, by user; engineDown makes that list
	// answer 503; readerCalls counts its requests.
	readerTasks map[uuid.UUID][]map[string]any
	engineDown  bool
	readerCalls int
}

func (f *fakePeers) setReaderTasks(user uuid.UUID, tasks ...map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.readerTasks[user] = tasks
}

func (f *fakePeers) setEngineDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.engineDown = down
}

func (f *fakePeers) readerCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.readerCalls
}

// contractsDepartment and tenderBDDepartment are the ids the Catalog fake gives the CONTRACTS and TENDER_BD codes.
var (
	contractsDepartment = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000c1")
	tenderBDDepartment  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000c2")
)

func (f *fakePeers) grant(tender uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.granted[tender] = true
}

func (f *fakePeers) checkedTenders() []uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]uuid.UUID(nil), f.checked...)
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
	f := &fakePeers{scripts: map[uuid.UUID]rebuildScript{}, granted: map[uuid.UUID]bool{}, readerTasks: map[uuid.UUID][]map[string]any{}}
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
	mux.HandleFunc("GET /engine/api/v1/tasks", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.readerCalls++
		reader, err := uuid.Parse(r.Header.Get("x-user-id"))
		if err != nil || r.URL.Query().Get("assignee_user_id") != reader.String() {
			http.Error(w, "not the reader's own list", http.StatusUnauthorized)
			return
		}
		if f.engineDown {
			http.Error(w, "engine down", http.StatusServiceUnavailable)
			return
		}
		items := []any{}
		for _, task := range f.readerTasks[reader] {
			if task["status"] == r.URL.Query().Get("status") {
				items = append(items, task)
			}
		}
		writeJSON(w, map[string]any{"items": items, "next_cursor": nil})
	})
	mux.HandleFunc("GET /catalog/api/v1/internal/departments", func(w http.ResponseWriter, r *http.Request) {
		if !asSystemCaller(w, r) {
			return
		}
		writeJSON(w, map[string]any{"departments": []map[string]any{
			{"id": contractsDepartment, "code": "CONTRACTS"}, {"id": tenderBDDepartment, "code": "TENDER_BD"},
		}})
	})
	mux.HandleFunc("POST /acl/internal/tenants/{tenant}/acl/batch-check", func(w http.ResponseWriter, r *http.Request) {
		if !asSystemCaller(w, r) {
			return
		}
		var in struct {
			Items []struct {
				TenderID uuid.UUID `json:"tender_id"`
			} `json:"items"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		results := make([]map[string]any, len(in.Items))
		for i, item := range in.Items {
			f.checked = append(f.checked, item.TenderID)
			level := "none"
			if f.granted[item.TenderID] {
				level = "view"
			}
			results[i] = map[string]any{"has_access": level != "none", "access_level": level}
		}
		writeJSON(w, map[string]any{"results": results})
	})
	f.Server = httptest.NewServer(mux)
	f.url = f.URL
	return f
}

func (f *fakePeers) close() { f.Close() }
