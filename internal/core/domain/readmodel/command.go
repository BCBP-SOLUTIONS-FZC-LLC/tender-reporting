// Package readmodel holds what an event or an export item changes in the read model (LLD §2.2): one command per row
// kind and field group, and the decoding of the consumed events into them.
package readmodel

import (
	"time"

	"github.com/google/uuid"
)

// Command is one change to one row kind or field group of the read model. Every command carries the sequence its row
// or group guards with, or none (a task row has no sequence).
type Command interface{ isCommand() }

// Rate is the base-currency value of one unit of a currency, as of a date (LLD §3.8).
type Rate struct {
	Currency string `json:"currency"`
	Rate     string `json:"rate"`
	AsOf     string `json:"as_of"`
}

// TenderState is the state group of a Tender row (LLD §2.2 item 2).
type TenderState struct {
	TenderID       uuid.UUID
	Seq            int64
	State          string
	HeldFromState  *string
	StateChangedAt time.Time
	TerminalAt     *time.Time
}

// TenderDetails is the details group of a Tender row (LLD §2.2 item 2). A decimal is kept as the string the event gives.
type TenderDetails struct {
	TenderID           uuid.UUID
	Seq                int64
	ClientID           *uuid.UUID
	Sector             *string
	Region             *string
	EstimatedValue     *string
	Currency           *string
	BDOwnerUserID      *uuid.UUID
	SubmissionDeadline *time.Time
}

// TenderDepartments is the departments group of a Tender row (LLD §2.2 item 4).
type TenderDepartments struct {
	TenderID            uuid.UUID
	Seq                 int64
	Version             int64
	SharedDepartmentIDs []uuid.UUID
}

// TenderReceived sets received_at once, outside every sequence guard (LLD §2.2 item 3).
type TenderReceived struct {
	TenderID   uuid.UUID
	ReceivedAt time.Time
}

// TenderRestricted sets the restricted flag on the Tender row and on its outcome row; nothing clears it (LLD §2.2 item 5).
type TenderRestricted struct {
	TenderID uuid.UUID
}

// Deliverable is a Deliverable row from TenderDeliverableChanged or an export item (LLD §3.3).
type Deliverable struct {
	DeliverableID             uuid.UUID
	TenderID                  uuid.UUID
	StageID                   uuid.UUID
	PackageID                 *uuid.UUID
	DeliverableKey            string
	OwningDepartmentID        uuid.UUID
	ContributingDepartmentIDs []uuid.UUID
	State                     string
	PrepareNodeKey            *string
	ReviewNodeKey             *string
	ApproveNodeKey            *string
	OwnerUserID               *uuid.UUID
	DueAt                     *time.Time
	RecordVersion             int64
	OccurredAt                time.Time
	Seq                       int64
}

// DeliverableAbandoned sets a Deliverable's state to abandoned under its sequence, and creates the row from the Stage
// and the owning department when it arrives first (LLD §2.2 item 7).
type DeliverableAbandoned struct {
	DeliverableID      uuid.UUID
	TenderID           uuid.UUID
	StageID            uuid.UUID
	OwningDepartmentID uuid.UUID
	OccurredAt         time.Time
	Seq                int64
}

// Section is a Section row (LLD §3.4).
type Section struct {
	SectionID     uuid.UUID
	TenderID      uuid.UUID
	DeliverableID uuid.UUID
	SectionState  string
	OccurredAt    time.Time
	Seq           int64
}

// Record types of LLD §2.2 item 6.
const (
	RecordSubmission = "submission"
	RecordResponse   = "response"
	RecordDecision   = "decision"
	RecordApproval   = "approval"
)

// StateSealed is the state of an approval record (LLD §2.2 item 6).
const StateSealed = "sealed"

// Record is a Submission, response, decision or approval row (LLD §3.5).
type Record struct {
	RecordID      uuid.UUID
	RecordType    string
	TenderID      uuid.UUID
	DeliverableID *uuid.UUID
	Kind          *string
	State         *string
	OccurredAt    time.Time
	Seq           int64
}

// Competitor is one competitor of an outcome record (LLD §3.6).
type Competitor struct {
	Name     string  `json:"name"`
	Price    *string `json:"price,omitempty"`
	Currency *string `json:"currency,omitempty"`
	Rank     *int    `json:"rank,omitempty"`
}

// Outcome is an outcome row (LLD §3.6). An absent bid_cost_by_category is an empty object (LLD §2.2 item 11).
type Outcome struct {
	OutcomeID         uuid.UUID
	TenderID          uuid.UUID
	FinalState        string
	ClientID          *uuid.UUID
	Sector            *string
	Region            *string
	Currency          *string
	ReasonCategory    *string
	EstimatedValue    *string
	AwardedValue      *string
	BidCostHours      *string
	BidCostAmount     *string
	BidCostCurrency   *string
	BidCostByCategory map[string]string
	WithdrawnBy       *string
	SubmittedAt       *time.Time
	ClosedOn          time.Time
	Competitors       []Competitor
	Restricted        bool
	RecordVersion     int64
	Seq               int64
}

// ExchangeRates replaces the tenant's exchange-rates row when its settings version is at or above the row's (LLD §2.2
// item 10). The event's changed_at is not stored.
type ExchangeRates struct {
	BaseCurrency    *string
	Rates           []Rate
	SettingsVersion int64
}

// Task fields every engine event carries (Reporting-Workflow Engine contract §3): the Tender is the engine's subject
// and the Stage its business key.
type Task struct {
	TaskID          uuid.UUID
	TenderID        uuid.UUID
	StageID         uuid.UUID
	NodeKey         string
	DepartmentID    uuid.UUID
	AssigneeUserIDs []uuid.UUID
}

// TaskCreated creates the row or fills only its empty columns (LLD §2.2 item 8).
type TaskCreated struct {
	Task
	DueAt *time.Time
}

// TaskClaimed sets the lead.
type TaskClaimed struct {
	Task
	ClaimedBy uuid.UUID
}

// TaskLeadFilled sets the lead of a task that has none, from the engine's open-task read; a lead an event already set
// stands, as the read is older than the events queued behind it (LLD §2.3 item 5).
type TaskLeadFilled struct {
	Task
	LeadUserID uuid.UUID
}

// TaskReassigned replaces OldUserID with NewUserID among the holders, and makes NewUserID the lead when OldUserID was.
type TaskReassigned struct {
	Task
	OldUserID *uuid.UUID
	NewUserID uuid.UUID
}

// Reasons a task ended (LLD §3.7).
const (
	EndCompleted  = "completed"
	EndDeferred   = "deferred"
	EndSuperseded = "superseded"
	EndFailed     = "failed"
)

// TaskEnded ends the task at the time of its event; an ended task never changes again.
type TaskEnded struct {
	Task
	Reason string
	At     time.Time
}

func (TenderState) isCommand()          {}
func (TenderDetails) isCommand()        {}
func (TenderDepartments) isCommand()    {}
func (TenderReceived) isCommand()       {}
func (TenderRestricted) isCommand()     {}
func (Deliverable) isCommand()          {}
func (DeliverableAbandoned) isCommand() {}
func (Section) isCommand()              {}
func (Record) isCommand()               {}
func (Outcome) isCommand()              {}
func (ExchangeRates) isCommand()        {}
func (TaskCreated) isCommand()          {}
func (TaskClaimed) isCommand()          {}
func (TaskLeadFilled) isCommand()       {}
func (TaskReassigned) isCommand()       {}
func (TaskEnded) isCommand()            {}
