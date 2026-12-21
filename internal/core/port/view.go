package port

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

// TenderStanding is what the read model says of a Tender and of a reader's standing on it (LLD §2.4 item 1).
type TenderStanding struct {
	// Found is false for a Tender the read model does not hold.
	Found      bool
	Restricted bool
	// ByDepartment is true when one of the reader's departments owns or contributes to a Deliverable of the Tender that
	// is not abandoned, or is among the Tender's shared departments.
	ByDepartment bool
	// ByOpenTask is true while the reader holds an open task of the Tender.
	ByOpenTask bool
}

// MappedTask is a task the read model holds with its Tender, which it holds too (LLD §2.6 item 3).
type MappedTask struct {
	TaskID        uuid.UUID
	TenderID      uuid.UUID
	DeliverableID *uuid.UUID
	Restricted    bool
}

// ViewStore reads the progress view and the workload views from the current generation, inside the transaction of the
// context (LLD §4.3 item 1, §4.5, §4.6).
type ViewStore interface {
	// TenderStanding reads the Tender's restricted flag and the reader's standing through departments and open tasks.
	TenderStanding(ctx context.Context, tenantID uuid.UUID, generation int32, tenderID, userID uuid.UUID, departments []uuid.UUID) (TenderStanding, error)
	// Progress reads every Deliverable of the Tender, with its open task's holder and its Sections, by key.
	Progress(ctx context.Context, tenantID uuid.UUID, generation int32, tenderID uuid.UUID) ([]view.ProgressDeliverable, error)
	// MappedTasks reads the Tender and Deliverable of each task the read model holds whose Tender it holds; any other
	// task is absent from the answer.
	MappedTasks(ctx context.Context, tenantID uuid.UUID, generation int32, taskIDs []uuid.UUID) ([]MappedTask, error)
	// DepartmentRestrictedTenders lists the restricted Tenders among a department's open tasks.
	DepartmentRestrictedTenders(ctx context.Context, tenantID uuid.UUID, generation int32, department uuid.UUID) ([]uuid.UUID, error)
	// DepartmentTasks reads up to limit open tasks of the department whose Tender the read model holds, by due date then
	// task id, leaving out a restricted Tender that is not in granted.
	DepartmentTasks(ctx context.Context, tenantID uuid.UUID, generation int32, department uuid.UUID, granted []uuid.UUID, limit int) ([]view.WorkloadItem, error)
}

// ReaderTask is a task of the reader as the engine's task list answers it (Reporting–Workflow Engine contract §4).
type ReaderTask struct {
	ID           uuid.UUID
	NodeKey      string
	DepartmentID uuid.UUID
	Status       string
	DueAt        *time.Time
}

// ReaderTaskPage is one page of the reader's tasks.
type ReaderTaskPage struct {
	Items      []ReaderTask
	NextCursor string
}

// ReaderTasks reads the Workflow Engine's task list as the reader.
type ReaderTasks interface {
	// ReaderTasks reads one page of the reader's tasks in one open status, with the reader's own identity; an empty
	// cursor reads the first. A missing answer or a 5xx is WORKFLOW_ENGINE_UNAVAILABLE.
	ReaderTasks(ctx context.Context, id identity.Identity, status, cursor string) (ReaderTaskPage, error)
}
