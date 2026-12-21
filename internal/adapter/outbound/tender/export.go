// Package tender is the client of the Tender Service's mesh-only reporting export (LLD §2.3 item 4.2, §7.3;
// Tender–Reporting contract §4).
package tender

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// ErrBadAnswer is an answer that is not a page of the kind asked for.
var ErrBadAnswer = errors.New("tender export: bad answer")

// pageLimit is the largest page the export gives (contract §4).
const pageLimit = 500

var _ port.TenderExport = (*Export)(nil)

// Export reads one page per call. The runner owns the retries and their backoff (LLD §7.3), so a call is made once.
type Export struct {
	peer    *peer.Client
	timeout time.Duration
}

func NewExport(p *peer.Client, timeout time.Duration) *Export {
	return &Export{peer: p, timeout: timeout}
}

type exportAnswer struct {
	Kind       string            `json:"kind"`
	AsOf       time.Time         `json:"as_of"`
	Items      []json.RawMessage `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

func (e *Export) ExportPage(ctx context.Context, tenantID uuid.UUID, kind, cursor string) (port.ExportPage, error) {
	query := url.Values{"kind": {kind}, "limit": {strconv.Itoa(pageLimit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var answer exportAnswer
	err := e.peer.Get(ctx, peer.Call{
		Path: fmt.Sprintf("/api/v1/internal/tenants/%s/reporting-export", tenantID), Query: query, Tenant: tenantID,
		Timeout: e.timeout, Operation: "reporting_export", Response: &answer,
	})
	if err != nil {
		return port.ExportPage{}, fmt.Errorf("read %s export page: %w", kind, err)
	}
	if answer.Kind != kind || answer.AsOf.IsZero() {
		return port.ExportPage{}, fmt.Errorf("%w: kind %q, snapshot time %v, asked for %s", ErrBadAnswer, answer.Kind, answer.AsOf, kind)
	}
	page := port.ExportPage{AsOf: answer.AsOf.UTC(), Items: answer.Items}
	if answer.NextCursor != nil {
		page.NextCursor = *answer.NextCursor
	}
	return page, nil
}
