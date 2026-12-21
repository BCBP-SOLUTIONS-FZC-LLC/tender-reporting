// Package view reads the progress view and the workload views from the current generation of the read model, in the
// transaction of the context (LLD §2.6, §4.5, §4.6).
package view

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/view/sqlcgen"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type Store struct {
	pool *pgcommon.Pool
}

var _ port.ViewStore = (*Store)(nil)

func New(pool *pgcommon.Pool) *Store { return &Store{pool: pool} }

func (s *Store) run(ctx context.Context, fn func(q *sqlcgen.Queries) error) error {
	return postgres.Exec(ctx, s.pool, func(db postgres.DBTX) error { return fn(sqlcgen.New(db)) })
}

// utc answers a time in UTC, whatever the zone of the host reading it.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := t.UTC()
	return &v
}

// texts gives a query a list that is never null, as text: an empty one matches nothing.
func texts(ids []uuid.UUID) []string {
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}

func (s *Store) TenderStanding(ctx context.Context, tenantID uuid.UUID, generation int32, tenderID, userID uuid.UUID, departments []uuid.UUID) (port.TenderStanding, error) {
	var out port.TenderStanding
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		row, err := q.TenderStanding(ctx, sqlcgen.TenderStandingParams{
			TenantID: tenantID, Generation: generation, TenderID: tenderID, UserID: userID, Departments: texts(departments),
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		out = port.TenderStanding{Found: true, Restricted: row.Restricted, ByDepartment: row.ByDepartment, ByOpenTask: row.ByOpenTask}
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

func (s *Store) Progress(ctx context.Context, tenantID uuid.UUID, generation int32, tenderID uuid.UUID) ([]domain.ProgressDeliverable, error) {
	out := []domain.ProgressDeliverable{}
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.ProgressDeliverables(ctx, sqlcgen.ProgressDeliverablesParams{TenantID: tenantID, Generation: generation, TenderID: tenderID})
		if err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		sections, err := q.ProgressSections(ctx, sqlcgen.ProgressSectionsParams{TenantID: tenantID, Generation: generation, TenderID: tenderID})
		if err != nil {
			return err //nolint:wrapcheck // the caller names the operation
		}
		byDeliverable := map[uuid.UUID][]domain.ProgressSection{}
		for _, sec := range sections {
			byDeliverable[sec.DeliverableID] = append(byDeliverable[sec.DeliverableID], domain.ProgressSection{SectionID: sec.SectionID, SectionState: sec.SectionState})
		}
		for _, r := range rows {
			d := domain.ProgressDeliverable{
				DeliverableID: r.DeliverableID, DeliverableKey: r.DeliverableKey, OwningDepartmentID: r.OwningDepartmentID,
				ContributingDepartmentIDs: r.ContributingDepartmentIds, State: r.State, OwnerUserID: r.OwnerUserID, DueAt: utc(r.DueAt),
				Overdue: r.Overdue, StepDueAt: utc(r.StepDueAt), Sections: byDeliverable[r.DeliverableID],
			}
			if d.Sections == nil {
				d.Sections = []domain.ProgressSection{}
			}
			if r.Held {
				d.Holder = &domain.Holder{LeadUserID: r.LeadUserID, AssigneeUserIDs: r.AssigneeUserIds}
			}
			out = append(out, d)
		}
		return nil
	})
	return out, err
}

func (s *Store) MappedTasks(ctx context.Context, tenantID uuid.UUID, generation int32, taskIDs []uuid.UUID) ([]port.MappedTask, error) {
	var out []port.MappedTask
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.MappedTasks(ctx, sqlcgen.MappedTasksParams{TenantID: tenantID, Generation: generation, TaskIds: texts(taskIDs)})
		for _, r := range rows {
			out = append(out, port.MappedTask{TaskID: r.TaskID, TenderID: r.TenderID, DeliverableID: r.DeliverableID, Restricted: r.Restricted})
		}
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

func (s *Store) DepartmentRestrictedTenders(ctx context.Context, tenantID uuid.UUID, generation int32, department uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		var err error
		out, err = q.DepartmentRestrictedTenders(ctx, sqlcgen.DepartmentRestrictedTendersParams{TenantID: tenantID, Generation: generation, DepartmentID: department})
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}

func (s *Store) DepartmentTasks(ctx context.Context, tenantID uuid.UUID, generation int32, department uuid.UUID, granted []uuid.UUID, limit int) ([]domain.WorkloadItem, error) {
	var out []domain.WorkloadItem
	err := s.run(ctx, func(q *sqlcgen.Queries) error {
		rows, err := q.DepartmentTasks(ctx, sqlcgen.DepartmentTasksParams{
			TenantID: tenantID, Generation: generation, DepartmentID: department, Granted: texts(granted), RowLimit: int32(limit), //nolint:gosec // a page limit
		})
		for _, r := range rows {
			out = append(out, domain.WorkloadItem{
				TaskID: r.TaskID, TenderID: r.TenderID, DeliverableID: r.DeliverableID, NodeKey: r.NodeKey, DepartmentID: r.DepartmentID, DueAt: utc(r.DueAt),
				Holders: &domain.Holders{AssigneeUserIDs: r.AssigneeUserIds, LeadUserID: r.LeadUserID},
			})
		}
		return err //nolint:wrapcheck // the caller names the operation
	})
	return out, err
}
