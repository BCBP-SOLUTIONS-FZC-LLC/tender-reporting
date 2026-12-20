// Package tenderacl is the client of the Tender ACL Service's batch grant check, which a report uses to leave out the
// restricted Tenders its reader holds no grant on (LLD §2.4 item 3, §7.3; contract TAC-5).
package tenderacl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var _ port.TenderACL = (*Client)(nil)

type Client struct {
	peer    *peer.Client
	timeout time.Duration
	now     func() time.Time
}

func New(p *peer.Client, timeout time.Duration) *Client {
	return &Client{peer: p, timeout: timeout, now: time.Now}
}

type answer struct {
	HasAccess   bool       `json:"has_access"`
	AccessLevel string     `json:"access_level"`
	ExpiresAt   *time.Time `json:"expires_at"`
}

// grantsView is a grant of level view, edit or approve that has not expired (LLD §2.4 item 3).
func (a answer) grantsView(now time.Time) bool {
	if !a.HasAccess {
		return false
	}
	switch a.AccessLevel {
	case "view", "edit", "approve":
	default:
		return false
	}
	return a.ExpiresAt == nil || a.ExpiresAt.After(now)
}

// GrantedTenders returns the tenders among the batch the user holds a view-level grant on, in the batch's order. A
// failed or unanswered call is TENDER_ACL_UNAVAILABLE after one retry (LLD §7.3).
func (c *Client) GrantedTenders(ctx context.Context, tenantID, userID uuid.UUID, tenders []uuid.UUID) ([]uuid.UUID, error) {
	if len(tenders) == 0 {
		return nil, nil
	}
	if len(tenders) > port.MaxGrantBatch {
		return nil, fmt.Errorf("batch grant check of %d tenders exceeds %d", len(tenders), port.MaxGrantBatch)
	}
	type item struct {
		TenderID uuid.UUID `json:"tender_id"`
		UserID   uuid.UUID `json:"user_id"`
	}
	req := struct {
		Items []item `json:"items"`
	}{Items: make([]item, len(tenders))}
	for i, id := range tenders {
		req.Items[i] = item{TenderID: id, UserID: userID}
	}
	var resp struct {
		Results []answer `json:"results"`
	}
	err := c.peer.Do(ctx, peer.Call{
		Method: http.MethodPost, Path: fmt.Sprintf("/internal/tenants/%s/acl/batch-check", tenantID), Tenant: tenantID,
		Body: req, Timeout: c.timeout, Retries: 1, Operation: "batch_check", Response: &resp,
	})
	if err != nil {
		return nil, mapError(err)
	}
	if len(resp.Results) != len(tenders) {
		return nil, errcode.New(errcode.InternalError, "")
	}
	now := c.now()
	var granted []uuid.UUID
	for i, a := range resp.Results {
		if a.grantsView(now) {
			granted = append(granted, tenders[i])
		}
	}
	return granted, nil
}

// mapError gives a failed check its answer: a missing answer or a server error is the ACL Service being unavailable, any
// other refusal or an undecodable answer a fault of ours.
func mapError(err error) error {
	var se *peer.StatusError
	switch {
	case errors.Is(err, peer.ErrUnavailable), errors.As(err, &se) && se.Status >= http.StatusInternalServerError:
		return errcode.Wrap(errcode.TenderACLUnavailable, "", err)
	}
	return errcode.Wrap(errcode.InternalError, "", err)
}
