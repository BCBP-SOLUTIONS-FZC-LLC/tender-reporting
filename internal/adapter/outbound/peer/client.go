package peer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
)

const (
	maxErrorBody = 64 << 10
	// maxBody bounds a peer's answer: a page of 500 export items.
	maxBody = 8 << 20
)

// ErrUnavailable is a call that got no answer: a refused connection, a reset or a timeout.
var ErrUnavailable = errors.New("peer unavailable")

// StatusError is a peer's answer outside 2xx. Code is the errorCode of its problem body, when it has one.
type StatusError struct {
	Peer   string
	Status int
	Code   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s answered %d %s", e.Peer, e.Status, e.Code)
}

// Client is the HTTP client of one peer. It calls as the system caller of the mesh routes (LLD §4.1 item 3).
type Client struct {
	name string
	base string
	http *http.Client
}

// New builds the client of one peer; name is its dependency name (LLD §7.4 item 2).
func New(name, baseURL string, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Client{name: name, base: strings.TrimRight(baseURL, "/"), http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Call is one read of a tenant's data. Timeout bounds the whole call, body included.
type Call struct {
	Path     string
	Query    url.Values
	Tenant   uuid.UUID
	Timeout  time.Duration
	Response any
}

// Get makes one call and decodes a JSON answer into Response. A refusal is a *StatusError and a missing answer is an
// ErrUnavailable; the caller decides what to retry.
func (c *Client) Get(ctx context.Context, call Call) error {
	ctx, cancel := context.WithTimeout(ctx, call.Timeout)
	defer cancel()
	target := c.base + call.Path
	if len(call.Query) > 0 {
		target += "?" + call.Query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("%s: build request: %w", c.name, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set(gincommon.HeaderUserID, identity.SystemUser)
	req.Header.Set(gincommon.HeaderTenantRoles, identity.SystemUser)
	req.Header.Set(gincommon.HeaderTenantID, call.Tenant.String())
	gincommon.InjectTraceContext(ctx, req.Header)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrUnavailable, c.name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return &StatusError{Peer: c.name, Status: resp.StatusCode, Code: problemCode(raw)}
	}
	if call.Response == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(call.Response); err != nil {
		return fmt.Errorf("%s: decode answer: %w", c.name, err)
	}
	return nil
}

func problemCode(raw []byte) string {
	p, err := problem.Decode(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	return p.ErrorCode
}
