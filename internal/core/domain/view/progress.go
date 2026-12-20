// Package view holds the shapes of the progress view and the workload views and the rules of the workload list: its
// request, its order and its cursor (LLD §2.6, §4.5, §4.6).
package view

import (
	"time"

	"github.com/google/uuid"
)

// Holder is who holds a Deliverable's open task (LLD §2.6 item 1).
type Holder struct {
	LeadUserID      *uuid.UUID  `json:"lead_user_id"`
	AssigneeUserIDs []uuid.UUID `json:"assignee_user_ids"`
}

// ProgressSection is a Section of a Deliverable.
type ProgressSection struct {
	SectionID    uuid.UUID `json:"section_id"`
	SectionState string    `json:"section_state"`
}

// ProgressDeliverable is a Deliverable in the progress view. Holder and StepDueAt are those of its open task, null when
// it has none (LLD §2.6 item 1).
type ProgressDeliverable struct {
	DeliverableID             uuid.UUID         `json:"deliverable_id"`
	DeliverableKey            *string           `json:"deliverable_key"`
	OwningDepartmentID        *uuid.UUID        `json:"owning_department_id"`
	ContributingDepartmentIDs []uuid.UUID       `json:"contributing_department_ids"`
	State                     string            `json:"state"`
	OwnerUserID               *uuid.UUID        `json:"owner_user_id"`
	DueAt                     *time.Time        `json:"due_at"`
	Overdue                   bool              `json:"overdue"`
	Holder                    *Holder           `json:"holder"`
	StepDueAt                 *time.Time        `json:"step_due_at"`
	Sections                  []ProgressSection `json:"sections"`
}

// Progress is a Tender's progress view, its Deliverables ordered by key (LLD §4.5).
type Progress struct {
	TenderID     uuid.UUID             `json:"tender_id"`
	AsOf         time.Time             `json:"as_of"`
	Deliverables []ProgressDeliverable `json:"deliverables"`
}
