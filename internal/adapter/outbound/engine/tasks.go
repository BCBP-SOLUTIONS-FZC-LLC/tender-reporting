// Package engine is the client of the Workflow Engine's task lists: the system-caller list, which a rebuild reads once per
// open status (LLD §2.3 item 4.2, §7.3; Reporting–Workflow Engine contract §5), and the reader's own list, which the
// workload view reads (LLD §4.6; contract §4).
package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// pageLimit is the engine's default and largest page (contract §5).
const pageLimit = 100

var (
	_ port.EngineTasks = (*Tasks)(nil)
	_ port.ReaderTasks = (*Tasks)(nil)
)

// Tasks reads one page per call; the runner owns the retries and their backoff (LLD §7.3).
type Tasks struct {
	peer    *peer.Client
	timeout time.Duration
}

func NewTasks(p *peer.Client, timeout time.Duration) *Tasks {
	return &Tasks{peer: p, timeout: timeout}
}

type taskAnswer struct {
	Items      []readmodel.OpenTask `json:"items"`
	NextCursor *string              `json:"next_cursor"`
}

type readerAnswer struct {
	Items []struct {
		ID           uuid.UUID  `json:"id"`
		NodeKey      string     `json:"node_key"`
		DepartmentID uuid.UUID  `json:"department_id"`
		Status       string     `json:"status"`
		DueAt        *time.Time `json:"due_at"`
	} `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// ReaderTasks reads one page of the reader's own tasks in one status, as the reader, with the 2 second timeout and the one
// retry of the contract (Reporting–Workflow Engine contract §4). A missing answer or a server error is
// WORKFLOW_ENGINE_UNAVAILABLE; any other refusal, or an answer that cannot be read, is a fault of ours.
func (t *Tasks) ReaderTasks(ctx context.Context, id identity.Identity, status, cursor string) (port.ReaderTaskPage, error) {
	query := url.Values{"assignee_user_id": {id.UserID.String()}, "status": {status}, "limit": {strconv.Itoa(pageLimit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var answer readerAnswer
	err := t.peer.Get(ctx, peer.Call{
		Path: "/api/v1/tasks", Query: query, Tenant: id.TenantID, As: &id, Timeout: t.timeout, Retries: 1, Operation: "reader_task_list", Response: &answer,
	})
	if err != nil {
		return port.ReaderTaskPage{}, mapReaderError(err)
	}
	page := port.ReaderTaskPage{Items: make([]port.ReaderTask, len(answer.Items))}
	for i, it := range answer.Items {
		page.Items[i] = port.ReaderTask{ID: it.ID, NodeKey: it.NodeKey, DepartmentID: it.DepartmentID, Status: it.Status}
		if it.DueAt != nil {
			due := it.DueAt.UTC()
			page.Items[i].DueAt = &due
		}
	}
	if answer.NextCursor != nil {
		page.NextCursor = *answer.NextCursor
	}
	return page, nil
}

func mapReaderError(err error) error {
	var se *peer.StatusError
	switch {
	case errors.Is(err, peer.ErrUnavailable), errors.As(err, &se) && se.Status >= http.StatusInternalServerError:
		return errcode.Wrap(errcode.WorkflowEngineUnavailable, "", err)
	}
	return errcode.Wrap(errcode.InternalError, "", err)
}

func (t *Tasks) OpenTasks(ctx context.Context, tenantID uuid.UUID, status, cursor string) (port.OpenTaskPage, error) {
	query := url.Values{"tenant_id": {tenantID.String()}, "status": {status}, "limit": {strconv.Itoa(pageLimit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	var answer taskAnswer
	err := t.peer.Get(ctx, peer.Call{Path: "/api/v1/internal/tasks", Query: query, Tenant: tenantID, Timeout: t.timeout, Operation: "task_list", Response: &answer})
	if err != nil {
		return port.OpenTaskPage{}, fmt.Errorf("read %s tasks: %w", status, err)
	}
	page := port.OpenTaskPage{Items: answer.Items}
	if answer.NextCursor != nil {
		page.NextCursor = *answer.NextCursor
	}
	return page, nil
}
