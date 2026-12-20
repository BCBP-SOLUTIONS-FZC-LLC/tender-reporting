package view

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// Workload reads the reader's own open tasks from the engine, or with a department the department's open tasks from the
// read model (LLD §4.6).
func (s *Service) Workload(ctx context.Context, req view.WorkloadRequest) (view.WorkloadPage, error) {
	id, ok := identity.From(ctx)
	if !ok {
		return view.WorkloadPage{}, errcode.Wrap(errcode.InternalError, "", errNoIdentity)
	}
	if req.Department != nil {
		return s.department(ctx, id, req)
	}
	return s.own(ctx, id, req)
}

// own reads the reader's open tasks from the engine, once per open status, and maps them through the read model. The
// tenant's state is read first, so a deleted or seeding tenant never reaches the engine (LLD §4.3 items 2 and 3). The
// engine's list names no Tender, so each task takes its Tender and Deliverable from the task's read-model row; a task
// the read model does not hold, or whose Tender it does not hold, is left out (LLD §2.4 item 6). The engine is read
// outside any transaction, and so is the Tender ACL Service (LLD §7.3).
func (s *Service) own(ctx context.Context, id identity.Identity, req view.WorkloadRequest) (view.WorkloadPage, error) {
	if err := s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
		_, err := s.open(ctx, id.TenantID)
		return err
	}); err != nil {
		return view.WorkloadPage{}, err
	}
	budget, stop := context.WithTimeout(ctx, s.d.EngineBudget)
	tasks, cut, err := s.engineTasks(budget, id)
	spent := err != nil && budget.Err() != nil && ctx.Err() == nil
	stop()
	if spent {
		return view.WorkloadPage{}, errcode.Wrap(errcode.WorkflowEngineUnavailable, "", err)
	}
	if err != nil {
		return view.WorkloadPage{}, err
	}
	var (
		g      gate
		found  []port.MappedTask
		byTask = map[uuid.UUID]port.MappedTask{}
	)
	err = s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
		var err error
		if g, err = s.open(ctx, id.TenantID); err != nil {
			return err
		}
		if len(tasks) == 0 {
			return nil
		}
		ids := make([]uuid.UUID, len(tasks))
		for i, t := range tasks {
			ids[i] = t.ID
		}
		if found, err = s.d.Store.MappedTasks(ctx, id.TenantID, g.generation, ids); err != nil {
			return fmt.Errorf("map the tasks: %w", err)
		}
		return nil
	})
	if err != nil {
		return view.WorkloadPage{}, err
	}
	var restricted []uuid.UUID
	for _, m := range found {
		byTask[m.TaskID] = m
		if m.Restricted {
			restricted = append(restricted, m.TenderID)
		}
	}
	granted := map[uuid.UUID]bool{}
	if len(restricted) > 0 {
		list, err := s.grants(ctx, id, unique(restricted))
		if err != nil {
			return view.WorkloadPage{}, err
		}
		for _, t := range list {
			granted[t] = true
		}
	}
	items := make([]view.WorkloadItem, 0, len(tasks))
	for _, t := range tasks {
		m, ok := byTask[t.ID]
		if !ok || (m.Restricted && !granted[m.TenderID]) {
			continue
		}
		status := t.Status
		items = append(items, view.WorkloadItem{
			TaskID: t.ID, TenderID: m.TenderID, DeliverableID: m.DeliverableID, NodeKey: t.NodeKey, DepartmentID: t.DepartmentID,
			Status: &status, DueAt: t.DueAt,
		})
	}
	view.Sort(items)
	if len(items) > view.MaxItems {
		items, cut = items[:view.MaxItems], true
	}
	return view.NewPage(g.asOf, items, cut, req), nil
}

// engineTasks reads every page of the reader's READY tasks and then of the IN_PROGRESS ones, up to maxEnginePages each.
// A task that moved from one status to the other between the two reads counts once, as the later read has it. cut is true
// when a list still had pages after the bound.
func (s *Service) engineTasks(ctx context.Context, id identity.Identity) (tasks []port.ReaderTask, cut bool, err error) {
	index := map[uuid.UUID]int{}
	for _, status := range []string{port.TaskReady, port.TaskInProgress} {
		cursor := ""
		for page := 0; ; page++ {
			if page == maxEnginePages {
				cut = true
				break
			}
			got, err := s.d.Engine.ReaderTasks(ctx, id, status, cursor)
			if err != nil {
				return nil, false, fmt.Errorf("read the engine's tasks: %w", err)
			}
			for _, t := range got.Items {
				if at, seen := index[t.ID]; seen {
					tasks[at] = t
					continue
				}
				index[t.ID] = len(tasks)
				tasks = append(tasks, t)
			}
			if cursor = got.NextCursor; cursor == "" {
				break
			}
		}
	}
	return tasks, cut, nil
}

func unique(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	out := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// department reads a department's open tasks from the read model (LLD §2.4 item 7, §2.6 item 4). The restricted Tenders
// among them are listed in one transaction, the reader's grants read outside it, and the tasks read in a second whose rows
// leave out every restricted Tender without a grant; with none restricted the one transaction reads both.
func (s *Service) department(ctx context.Context, id identity.Identity, req view.WorkloadRequest) (view.WorkloadPage, error) {
	dept := *req.Department
	if !id.IsTenderAdmin() && !id.IsTenantAdmin() && id.LevelIn(dept) != identity.LevelApprover {
		return view.WorkloadPage{}, errcode.New(errcode.RoleInsufficient, "")
	}
	var (
		items      []view.WorkloadItem
		asOf       time.Time
		restricted []uuid.UUID
	)
	tasks := func(ctx context.Context, g gate, granted []uuid.UUID) (err error) {
		if items, err = s.d.Store.DepartmentTasks(ctx, id.TenantID, g.generation, dept, granted, view.MaxItems+1); err != nil {
			return fmt.Errorf("read the department's tasks: %w", err)
		}
		return nil
	}
	err := s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
		g, err := s.open(ctx, id.TenantID)
		if err != nil {
			return err
		}
		asOf = g.asOf
		if restricted, err = s.d.Store.DepartmentRestrictedTenders(ctx, id.TenantID, g.generation, dept); err != nil {
			return fmt.Errorf("list restricted Tenders: %w", err)
		}
		if len(restricted) > 0 {
			return nil
		}
		return tasks(ctx, g, []uuid.UUID{})
	})
	if err != nil {
		return view.WorkloadPage{}, err
	}
	if len(restricted) > 0 {
		granted, err := s.grants(ctx, id, restricted)
		if err != nil {
			return view.WorkloadPage{}, err
		}
		if err := s.d.Tx.RunInSnapshot(ctx, id.TenantID, func(ctx context.Context) error {
			g, err := s.open(ctx, id.TenantID)
			if err != nil {
				return err
			}
			asOf = g.asOf
			return tasks(ctx, g, granted)
		}); err != nil {
			return view.WorkloadPage{}, err
		}
	}
	truncated := len(items) > view.MaxItems
	if truncated {
		items = items[:view.MaxItems]
	}
	return view.NewPage(asOf, items, truncated, req), nil
}
