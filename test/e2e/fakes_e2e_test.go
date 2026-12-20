//go:build e2e

package e2e_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
)

// fakePeers is one httptest server standing in for the Tender Service (under /tender), the Workflow Engine (under
// /engine), the Tender ACL Service (under /acl) and the Catalog (under /catalog). Each answers the liveness path
// /readyz reports.
type fakePeers struct {
	*httptest.Server
	url string
}

func startPeers() *fakePeers {
	ok := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}
	mux := http.NewServeMux()
	for _, peer := range []string{"tender", "engine", "acl", "catalog"} {
		mux.HandleFunc("GET /"+peer+"/healthz", ok)
	}
	s := httptest.NewServer(mux)
	return &fakePeers{Server: s, url: s.URL}
}

func (f *fakePeers) close() { f.Close() }
