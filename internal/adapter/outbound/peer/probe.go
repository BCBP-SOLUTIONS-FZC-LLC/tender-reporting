// Package peer reaches the service's peers over HTTP. Stage by stage it grows the clients of the Tender Service, the
// Workflow Engine, the Tender ACL Service and the Catalog; the first piece is the liveness probe /readyz reports.
package peer

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// The dependency names the readiness answer and the dependency metrics use (LLD §7.4 item 2).
const (
	TenderService  = "tender-service"
	WorkflowEngine = "workflow-engine"
	TenderACL      = "tender-acl"
	Catalog        = "catalog"
)

// Probe asks a peer's /healthz. A transport error or a status outside 2xx is an error. The answer is reported by
// /readyz and never gates it (LLD §8.1 item 1).
func Probe(client *http.Client, baseURL string) func(ctx context.Context) error {
	url := strings.TrimRight(baseURL, "/") + "/healthz"
	return func(ctx context.Context) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return fmt.Errorf("probe %s: %w", url, err)
		}
		resp, err := client.Do(req)
		if err != nil {
			return fmt.Errorf("probe %s: %w", url, err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("probe %s: status %d", url, resp.StatusCode)
		}
		return nil
	}
}
