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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

const (
	maxErrorBody = 64 << 10
	// maxBody bounds a peer's answer: a page of 500 export items.
	maxBody = 8 << 20
	// headerDepartments is the gateway's departments header, forwarded as the reader sent it.
	headerDepartments = "x-departments"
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
	name    string
	base    string
	http    *http.Client
	metrics port.Metrics
}

// New builds the client of one peer; name is its dependency name (LLD §7.4 item 2).
func New(name, baseURL string, transport http.RoundTripper) *Client {
	if transport == nil {
		transport = http.DefaultTransport
	}
	return &Client{name: name, base: strings.TrimRight(baseURL, "/"), metrics: port.NopMetrics{}, http: &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// WithMetrics sets where every attempt's wall time is recorded as platform_dependency_request_seconds (LLD §7.4 item 2).
func (c *Client) WithMetrics(m port.Metrics) *Client {
	c.metrics = m
	return c
}

// Call is one request about a tenant. Timeout bounds one attempt, body included.
type Call struct {
	// Method is GET when empty.
	Method string
	Path   string
	Query  url.Values
	// Body is sent as JSON when set.
	Body   any
	Tenant uuid.UUID
	// As is the reader whose own identity the call forwards instead of the system caller's (Reporting–Workflow Engine
	// contract §4).
	As      *identity.Identity
	Timeout time.Duration
	// Retries are the extra attempts after a missing answer or a 5xx; a refusal below 500 is never retried.
	Retries int
	// Operation names the call in the dependency metric.
	Operation string
	Response  any
}

// Get makes one GET call; see Do.
func (c *Client) Get(ctx context.Context, call Call) error {
	call.Method = http.MethodGet
	return c.Do(ctx, call)
}

// Do makes the call and decodes a JSON answer into Response. A refusal is a *StatusError and a missing answer is an
// ErrUnavailable. Only the retries the call asks for are made; otherwise the caller decides what to retry.
func (c *Client) Do(ctx context.Context, call Call) error {
	var body []byte
	if call.Body != nil {
		var err error
		if body, err = json.Marshal(call.Body); err != nil {
			return fmt.Errorf("%s: encode body: %w", c.name, err)
		}
	}
	var err error
	for attempt := 0; attempt <= call.Retries; attempt++ {
		if err = c.once(ctx, call, body); !retryable(err) || ctx.Err() != nil {
			return err
		}
	}
	return err
}

func retryable(err error) bool {
	var se *StatusError
	return errors.Is(err, ErrUnavailable) || (errors.As(err, &se) && se.Status >= http.StatusInternalServerError)
}

func (c *Client) once(ctx context.Context, call Call, body []byte) error {
	started := time.Now()
	err := c.attempt(ctx, call, body)
	outcome := "success"
	if err != nil {
		outcome = "error"
	}
	c.metrics.DependencyRequest(c.name, call.Operation, outcome, time.Since(started))
	return err
}

func (c *Client) attempt(ctx context.Context, call Call, body []byte) error {
	ctx, cancel := context.WithTimeout(ctx, call.Timeout)
	defer cancel()
	target := c.base + call.Path
	if len(call.Query) > 0 {
		target += "?" + call.Query.Encode()
	}
	method := call.Method
	if method == "" {
		method = http.MethodGet
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("%s: build request: %w", c.name, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if as := call.As; as != nil {
		req.Header.Set(gincommon.HeaderUserID, as.UserID.String())
		req.Header.Set(gincommon.HeaderTenantRoles, strings.Join(as.Roles, ","))
		req.Header.Set(gincommon.HeaderTenantID, as.TenantID.String())
		req.Header.Set(headerDepartments, identity.FormatDepartments(as.Departments))
	} else {
		req.Header.Set(gincommon.HeaderUserID, identity.SystemUser)
		req.Header.Set(gincommon.HeaderTenantRoles, identity.SystemUser)
		req.Header.Set(gincommon.HeaderTenantID, call.Tenant.String())
	}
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
	// Read before decoding, so that an answer that breaks off is told from one that is malformed.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return fmt.Errorf("%w: %s: read answer: %w", ErrUnavailable, c.name, err)
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(call.Response); err != nil {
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
