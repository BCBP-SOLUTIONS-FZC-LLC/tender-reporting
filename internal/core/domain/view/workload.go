package view

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

// Limits of the workload list (LLD §4.6).
const (
	DefaultLimit = 50
	MaxLimit     = 100
	// MaxItems is how many open tasks a list keeps after the filter; more is reported as truncated.
	MaxItems = 500
)

// Holders are the holders of a task in a department's list.
type Holders struct {
	AssigneeUserIDs []uuid.UUID `json:"assignee_user_ids"`
	LeadUserID      *uuid.UUID  `json:"lead_user_id"`
}

// WorkloadItem is an open task. Status is null in a department's list, which also carries the Holders (LLD §4.6).
type WorkloadItem struct {
	TaskID        uuid.UUID  `json:"task_id"`
	TenderID      uuid.UUID  `json:"tender_id"`
	DeliverableID *uuid.UUID `json:"deliverable_id"`
	NodeKey       string     `json:"node_key"`
	DepartmentID  uuid.UUID  `json:"department_id"`
	Status        *string    `json:"status"`
	DueAt         *time.Time `json:"due_at"`
	*Holders
}

// WorkloadPage is a page of open tasks.
type WorkloadPage struct {
	AsOf       time.Time      `json:"as_of"`
	Items      []WorkloadItem `json:"items"`
	NextCursor *string        `json:"next_cursor"`
	Truncated  bool           `json:"truncated"`
}

// WorkloadRequest is a workload read, validated. A nil Department asks for the reader's own tasks.
type WorkloadRequest struct {
	Department *uuid.UUID
	Offset     int
	Limit      int
}

const maxCursorLength = 1024

var queryParams = []string{"department_id", "cursor", "limit"}

func invalid(field, message string) error {
	return errcode.New(errcode.ValidationFailed, "A parameter is invalid.").WithFields(errcode.FieldError{Field: field, Message: message})
}

// ParseWorkloadRequest validates the query (LLD §4.6).
func ParseWorkloadRequest(q url.Values) (WorkloadRequest, error) {
	for name, values := range q {
		if !slices.Contains(queryParams, name) {
			return WorkloadRequest{}, invalid(name, "the workload view does not take the parameter")
		}
		if len(values) != 1 || values[0] == "" {
			return WorkloadRequest{}, invalid(name, "one non-empty value")
		}
	}
	req := WorkloadRequest{Limit: DefaultLimit}
	if v := q.Get("department_id"); v != "" {
		id, err := uuid.Parse(v)
		if err != nil {
			return WorkloadRequest{}, invalid("department_id", "a UUID")
		}
		req.Department = &id
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxLimit {
			return WorkloadRequest{}, invalid("limit", "an integer from 1 to 100")
		}
		req.Limit = n
	}
	if v := q.Get("cursor"); v != "" {
		offset, err := decodeCursor(v)
		if err != nil {
			return WorkloadRequest{}, err
		}
		req.Offset = offset
	}
	return req, nil
}

// cursor is the offset into the sorted list, which the next request reads again (LLD §4.6).
type cursor struct {
	Offset *int `json:"o"`
}

func encodeCursor(offset int) string {
	raw, _ := json.Marshal(cursor{Offset: &offset}) //nolint:errchkjson // an int always encodes
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCursor(s string) (int, error) {
	bad := errcode.New(errcode.InvalidCursor, "")
	if len(s) > maxCursorLength {
		return 0, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return 0, bad
	}
	var c cursor
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || c.Offset == nil || *c.Offset < 0 || *c.Offset > MaxItems {
		return 0, bad
	}
	return *c.Offset, nil
}

// Sort orders tasks by due date, a task with none last, then by task id (LLD §4.6).
func Sort(items []WorkloadItem) {
	slices.SortFunc(items, func(a, b WorkloadItem) int {
		switch {
		case a.DueAt != nil && b.DueAt == nil:
			return -1
		case a.DueAt == nil && b.DueAt != nil:
			return 1
		case a.DueAt != nil && b.DueAt != nil:
			if c := a.DueAt.Compare(*b.DueAt); c != 0 {
				return c
			}
		}
		return bytes.Compare(a.TaskID[:], b.TaskID[:])
	})
}

// NewPage cuts the page the request asks for out of the sorted list, with the cursor of the next (LLD §4.6).
func NewPage(asOf time.Time, items []WorkloadItem, truncated bool, req WorkloadRequest) WorkloadPage {
	page := WorkloadPage{AsOf: asOf, Items: []WorkloadItem{}, Truncated: truncated}
	if req.Offset >= len(items) {
		return page
	}
	end := min(req.Offset+req.Limit, len(items))
	page.Items = items[req.Offset:end]
	if end < len(items) {
		next := encodeCursor(end)
		page.NextCursor = &next
	}
	return page
}
