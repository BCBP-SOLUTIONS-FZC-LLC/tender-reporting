package readmodel

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Export kinds of the Tender Service's reporting export (Tender–Reporting contract §4), in the order a rebuild reads them.
const (
	KindTender        = "tender"
	KindDeliverable   = "deliverable"
	KindSection       = "section"
	KindRecord        = "record"
	KindOutcome       = "outcome"
	KindExchangeRates = "exchange_rates"
)

// ExportKinds lists every kind a rebuild reads (LLD §2.3 item 4.2).
var ExportKinds = []string{KindTender, KindDeliverable, KindSection, KindRecord, KindOutcome, KindExchangeRates}

// DecodeExportItem turns one item of the reporting export into the commands it makes, each under the item's chain
// sequence or settings version (LLD §2.2, Tender–Reporting contract §4). An item of the Deliverable, Section, outcome
// and exchange-rates kinds carries every field of the event of the same name, so it decodes as that event.
func DecodeExportItem(kind string, data []byte) ([]Command, error) {
	switch kind {
	case KindTender:
		return decodeTenderItem(data)
	case KindDeliverable:
		return decodeDeliverable(data)
	case KindSection:
		return decodeSection(data)
	case KindRecord:
		return decodeRecordItem(data)
	case KindOutcome:
		return decodeOutcome(data)
	case KindExchangeRates:
		return decodeRates(data)
	}
	return nil, fmt.Errorf("%w: export kind %s", ErrUnknownType, kind)
}

// decodeTenderItem makes the state, details and departments groups of a Tender at the item's sequence, the receipt time
// and the restricted flag (contract §4.1).
func decodeTenderItem(data []byte) ([]Command, error) {
	in, err := parse[struct {
		detailsIn
		State               string      `json:"state"`
		StateChangedAt      time.Time   `json:"state_changed_at"`
		TerminalAt          *time.Time  `json:"terminal_at"`
		HeldFromState       *string     `json:"held_from_state"`
		ReceivedAt          time.Time   `json:"received_at"`
		SharedDepartmentIDs []uuid.UUID `json:"shared_department_ids"`
		DepartmentsVersion  int64       `json:"departments_version"`
	}](data)
	if err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	if in.State == "" || in.StateChangedAt.IsZero() || in.ReceivedAt.IsZero() || in.SharedDepartmentIDs == nil {
		return nil, invalid("state, state_changed_at, received_at or shared_department_ids is missing")
	}
	cmds := []Command{
		TenderState{
			TenderID: in.TenderID, Seq: in.Seq, State: in.State, HeldFromState: in.HeldFromState,
			StateChangedAt: in.StateChangedAt.UTC(), TerminalAt: utc(in.TerminalAt),
		},
		in.command(),
		TenderDepartments{TenderID: in.TenderID, Seq: in.Seq, Version: in.DepartmentsVersion, SharedDepartmentIDs: in.SharedDepartmentIDs},
		TenderReceived{TenderID: in.TenderID, ReceivedAt: in.ReceivedAt.UTC()},
	}
	return withRestricted(cmds, in.Restricted, in.TenderID), nil
}

// decodeRecordItem makes the record row an item names by its record type (contract §4.5).
func decodeRecordItem(data []byte) ([]Command, error) {
	in, err := parse[struct {
		RecordType    string     `json:"record_type"`
		RecordID      uuid.UUID  `json:"record_id"`
		TenderID      uuid.UUID  `json:"tender_id"`
		DeliverableID *uuid.UUID `json:"deliverable_id"`
		Kind          *string    `json:"kind"`
		State         *string    `json:"state"`
		OccurredAt    time.Time  `json:"occurred_at"`
		Seq           int64      `json:"chain_seq"`
	}](data)
	if err != nil {
		return nil, err
	}
	switch in.RecordType {
	case RecordSubmission, RecordResponse, RecordDecision, RecordApproval:
	default:
		return nil, invalid("record_type %q is not a record type", in.RecordType)
	}
	if in.RecordID == uuid.Nil || in.TenderID == uuid.Nil || in.Seq < 1 || in.OccurredAt.IsZero() {
		return nil, invalid("a required record field is missing")
	}
	if in.RecordType == RecordApproval && in.State == nil {
		sealed := StateSealed
		in.State = &sealed
	}
	return []Command{Record{
		RecordID: in.RecordID, RecordType: in.RecordType, TenderID: in.TenderID, DeliverableID: in.DeliverableID, Kind: in.Kind,
		State: in.State, OccurredAt: in.OccurredAt.UTC(), Seq: in.Seq,
	}}, nil
}

// OpenTask is one task of the engine's system-caller task list (Reporting–Workflow Engine contract §5).
type OpenTask struct {
	ID           uuid.UUID  `json:"id"`
	SubjectID    string     `json:"subject_id"`
	BusinessKey  string     `json:"business_key"`
	NodeKey      string     `json:"node_key"`
	DepartmentID uuid.UUID  `json:"department_id"`
	Status       string     `json:"status"`
	DueAt        *time.Time `json:"due_at"`
	Assignments  []struct {
		UserID uuid.UUID `json:"user_id"`
		IsLead bool      `json:"is_lead"`
	} `json:"assignments"`
}

// OpenTaskCommands makes the commands that restore an open task: the row with its holders and due date, filled where
// empty, and its lead, filled where empty, so a task event that already arrived stands (LLD §2.2 item 8). ok is false for
// a task of an instance whose subject or business key is no Tender or Stage id, which no Tender owns.
func OpenTaskCommands(t OpenTask) (cmds []Command, ok bool) {
	tenderID, errTender := uuid.Parse(t.SubjectID)
	stageID, errStage := uuid.Parse(t.BusinessKey)
	if errTender != nil || errStage != nil {
		return nil, false
	}
	holders := make([]uuid.UUID, 0, len(t.Assignments))
	var lead *uuid.UUID
	for _, a := range t.Assignments {
		holders = append(holders, a.UserID)
		if a.IsLead && lead == nil {
			lead = &a.UserID
		}
	}
	task := Task{TaskID: t.ID, TenderID: tenderID, StageID: stageID, NodeKey: t.NodeKey, DepartmentID: t.DepartmentID, AssigneeUserIDs: holders}
	cmds = []Command{TaskCreated{Task: task, DueAt: utc(t.DueAt)}}
	if lead != nil {
		cmds = append(cmds, TaskLeadFilled{Task: task, LeadUserID: *lead})
	}
	return cmds, true
}
