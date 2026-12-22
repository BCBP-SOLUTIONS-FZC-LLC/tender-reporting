package readmodel

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
)

// Stream names a consumed queue (LLD §5.1).
type Stream string

const (
	StreamTender   Stream = "tender-reporting-q"
	StreamWorkflow Stream = "wf-workflow-reporting-q"
)

var (
	// ErrUnknownType is a type the stream's handlers do not list: it is acknowledged and ignored (LLD §5.1 item 1).
	ErrUnknownType = errors.New("readmodel: unknown event type")
	// ErrInvalidPayload is a payload that fails its schema: it goes to the dead-letter queue (LLD §5.1 item 3).
	ErrInvalidPayload = errors.New("readmodel: invalid event payload")
	// ErrNotTender is an engine task event whose subject or business key is not a UUID: it belongs to another workflow
	// and is acknowledged and skipped (LLD §5.1 item 2).
	ErrNotTender = errors.New("readmodel: task of another workflow")
)

var (
	decimalPattern  = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	currencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)
)

// lifecycleTypes are the 14 Tender lifecycle events (LLD §5.1): each makes the state and details groups.
var lifecycleTypes = map[string]bool{
	"TenderReceived": true, "TenderAccepted": true, "TenderActivated": true, "TenderRevisionStarted": true,
	"TenderSubmitted": true, "TenderHeld": true, "TenderResumed": true, "TenderWon": true, "TenderContracted": true,
	"TenderLost": true, "TenderDeclined": true, "TenderRejected": true, "TenderWithdrawn": true, "TenderLapsed": true,
}

var taskEnds = map[string]string{
	"WorkflowTaskCompleted": EndCompleted, "WorkflowTaskDeferred": EndDeferred,
	"WorkflowTaskSuperseded": EndSuperseded, "WorkflowTaskFailed": EndFailed,
}

// Decode turns one event of a stream into the commands it makes (LLD §2.2, §5.1). eventTime is the envelope time, which
// ends a task.
func Decode(stream Stream, eventType string, eventTime time.Time, data []byte) ([]Command, error) {
	switch stream {
	case StreamTender:
		return decodeTender(eventType, data)
	case StreamWorkflow:
		return decodeWorkflow(eventType, eventTime.UTC(), data)
	}
	return nil, fmt.Errorf("%w: stream %q", ErrUnknownType, stream)
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidPayload, fmt.Sprintf(format, args...))
}

func parse[T any](data []byte) (T, error) {
	var v T
	if err := json.Unmarshal(data, &v); err != nil {
		return v, invalid("%v", err)
	}
	return v, nil
}

func decimalOK(name string, v *string) error {
	if v != nil && !decimalPattern.MatchString(*v) {
		return invalid("%s is not a decimal", name)
	}
	return nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func decodeTender(eventType string, data []byte) ([]Command, error) {
	if lifecycleTypes[eventType] {
		return decodeLifecycle(eventType, data)
	}
	switch eventType {
	case "TenderDetailsChanged":
		return decodeDetailsChanged(data)
	case "TenderRestricted":
		return decodeRestricted(data)
	case "TenderDepartmentsChanged":
		return decodeDepartments(data)
	case "TenderDeliverableChanged":
		return decodeDeliverable(data)
	case "TenderDeliverableAbandoned":
		return decodeAbandoned(data)
	case "TenderSectionSubmitted", "TenderSectionReviewed", "TenderSectionReturned":
		return decodeSection(data)
	case "TenderSubmissionIssued", "TenderSubmissionResponseReceived", "TenderDecisionRecorded", "TenderDeliverableApproved":
		return decodeRecord(eventType, data)
	case "TenderOutcomeRecorded":
		return decodeOutcome(data)
	case "TenderTenantExchangeRatesChanged":
		return decodeRates(data)
	}
	return nil, fmt.Errorf("%w: %s", ErrUnknownType, eventType)
}

// detailsIn is the details group every lifecycle event and TenderDetailsChanged carries.
type detailsIn struct {
	TenderID           uuid.UUID  `json:"tender_id"`
	Seq                int64      `json:"chain_seq"`
	Restricted         bool       `json:"restricted"`
	ClientID           *uuid.UUID `json:"client_id"`
	Sector             *string    `json:"sector"`
	Region             *string    `json:"region"`
	EstimatedValue     *string    `json:"estimated_value"`
	Currency           *string    `json:"estimated_value_currency"`
	BDOwnerUserID      *uuid.UUID `json:"bd_owner_user_id"`
	SubmissionDeadline *time.Time `json:"submission_deadline"`
}

func (d detailsIn) check() error {
	if d.TenderID == uuid.Nil {
		return invalid("tender_id is missing")
	}
	if d.Seq < 1 {
		return invalid("chain_seq is missing")
	}
	return decimalOK("estimated_value", d.EstimatedValue)
}

func (d detailsIn) command() TenderDetails {
	return TenderDetails{
		TenderID: d.TenderID, Seq: d.Seq, ClientID: d.ClientID, Sector: d.Sector, Region: d.Region,
		EstimatedValue: d.EstimatedValue, Currency: d.Currency, BDOwnerUserID: d.BDOwnerUserID,
		SubmissionDeadline: utc(d.SubmissionDeadline),
	}
}

// The restriction goes first, so a transaction takes its lock before it holds the row of the Tender, in the same order
// as an outcome does (LLD §2.2 item 5).
func withRestricted(cmds []Command, restricted bool, tenderID uuid.UUID) []Command {
	if restricted {
		return append([]Command{TenderRestricted{TenderID: tenderID}}, cmds...)
	}
	return cmds
}

func decodeLifecycle(eventType string, data []byte) ([]Command, error) {
	in, err := parse[struct {
		detailsIn
		State          string     `json:"state"`
		StateChangedAt time.Time  `json:"state_changed_at"`
		TerminalAt     *time.Time `json:"terminal_at"`
		HeldFromState  *string    `json:"held_from_state"`
		ReceivedAt     *time.Time `json:"received_at"`
	}](data)
	if err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	if in.State == "" || in.StateChangedAt.IsZero() {
		return nil, invalid("state or state_changed_at is missing")
	}
	cmds := []Command{
		TenderState{
			TenderID: in.TenderID, Seq: in.Seq, State: in.State, HeldFromState: in.HeldFromState,
			StateChangedAt: in.StateChangedAt.UTC(), TerminalAt: utc(in.TerminalAt),
		},
		in.command(),
	}
	if eventType == "TenderReceived" {
		if in.ReceivedAt == nil || in.ReceivedAt.IsZero() {
			return nil, invalid("received_at is missing")
		}
		cmds = append(cmds, TenderReceived{TenderID: in.TenderID, ReceivedAt: in.ReceivedAt.UTC()})
	}
	return withRestricted(cmds, in.Restricted, in.TenderID), nil
}

func decodeDetailsChanged(data []byte) ([]Command, error) {
	in, err := parse[detailsIn](data)
	if err != nil {
		return nil, err
	}
	if err := in.check(); err != nil {
		return nil, err
	}
	return withRestricted([]Command{in.command()}, in.Restricted, in.TenderID), nil
}

func decodeRestricted(data []byte) ([]Command, error) {
	in, err := parse[struct {
		TenderID uuid.UUID `json:"tender_id"`
		Seq      int64     `json:"chain_seq"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.TenderID == uuid.Nil || in.Seq < 1 {
		return nil, invalid("tender_id or chain_seq is missing")
	}
	return []Command{TenderRestricted{TenderID: in.TenderID}}, nil
}

func decodeDepartments(data []byte) ([]Command, error) {
	in, err := parse[struct {
		TenderID    uuid.UUID `json:"tender_id"`
		Seq         int64     `json:"chain_seq"`
		Version     int64     `json:"version"`
		Restricted  bool      `json:"restricted"`
		Departments *[]struct {
			DepartmentID uuid.UUID `json:"department_id"`
			Relation     string    `json:"relation"`
		} `json:"departments"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.TenderID == uuid.Nil || in.Seq < 1 || in.Departments == nil {
		return nil, invalid("tender_id, chain_seq or departments is missing")
	}
	shared := []uuid.UUID{}
	for _, d := range *in.Departments {
		if d.DepartmentID == uuid.Nil {
			return nil, invalid("a department has no id")
		}
		if d.Relation == "shared" {
			shared = append(shared, d.DepartmentID)
		}
	}
	cmds := []Command{TenderDepartments{TenderID: in.TenderID, Seq: in.Seq, Version: in.Version, SharedDepartmentIDs: shared}}
	return withRestricted(cmds, in.Restricted, in.TenderID), nil
}

func decodeDeliverable(data []byte) ([]Command, error) {
	in, err := parse[struct {
		Seq                       int64       `json:"chain_seq"`
		TenderID                  uuid.UUID   `json:"tender_id"`
		DeliverableID             uuid.UUID   `json:"deliverable_id"`
		StageID                   uuid.UUID   `json:"stage_id"`
		PackageID                 *uuid.UUID  `json:"package_id"`
		DeliverableKey            string      `json:"deliverable_key"`
		OwningDepartmentID        uuid.UUID   `json:"owning_department_id"`
		ContributingDepartmentIDs []uuid.UUID `json:"contributing_department_ids"`
		State                     string      `json:"state"`
		PrepareNodeKey            *string     `json:"prepare_node_key"`
		ReviewNodeKey             *string     `json:"review_node_key"`
		ApproveNodeKey            *string     `json:"approve_node_key"`
		OwnerUserID               *uuid.UUID  `json:"owner_user_id"`
		DueAt                     *time.Time  `json:"due_at"`
		RecordVersion             int64       `json:"record_version"`
		OccurredAt                time.Time   `json:"occurred_at"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.Seq < 1 || in.TenderID == uuid.Nil || in.DeliverableID == uuid.Nil || in.StageID == uuid.Nil ||
		in.OwningDepartmentID == uuid.Nil || in.State == "" || in.OccurredAt.IsZero() {
		return nil, invalid("a required Deliverable field is missing")
	}
	if in.ContributingDepartmentIDs == nil {
		in.ContributingDepartmentIDs = []uuid.UUID{}
	}
	return []Command{Deliverable{
		DeliverableID: in.DeliverableID, TenderID: in.TenderID, StageID: in.StageID, PackageID: in.PackageID,
		DeliverableKey: in.DeliverableKey, OwningDepartmentID: in.OwningDepartmentID,
		ContributingDepartmentIDs: in.ContributingDepartmentIDs, State: in.State, PrepareNodeKey: in.PrepareNodeKey,
		ReviewNodeKey: in.ReviewNodeKey, ApproveNodeKey: in.ApproveNodeKey, OwnerUserID: in.OwnerUserID,
		DueAt: utc(in.DueAt), RecordVersion: in.RecordVersion, OccurredAt: in.OccurredAt.UTC(), Seq: in.Seq,
	}}, nil
}

func decodeAbandoned(data []byte) ([]Command, error) {
	in, err := parse[struct {
		Seq                int64     `json:"chain_seq"`
		TenderID           uuid.UUID `json:"tender_id"`
		DeliverableID      uuid.UUID `json:"deliverable_id"`
		StageID            uuid.UUID `json:"stage_id"`
		OwningDepartmentID uuid.UUID `json:"owning_department_id"`
		OccurredAt         time.Time `json:"occurred_at"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.Seq < 1 || in.TenderID == uuid.Nil || in.DeliverableID == uuid.Nil || in.StageID == uuid.Nil ||
		in.OwningDepartmentID == uuid.Nil || in.OccurredAt.IsZero() {
		return nil, invalid("a required abandonment field is missing")
	}
	return []Command{DeliverableAbandoned{
		DeliverableID: in.DeliverableID, TenderID: in.TenderID, StageID: in.StageID,
		OwningDepartmentID: in.OwningDepartmentID, OccurredAt: in.OccurredAt.UTC(), Seq: in.Seq,
	}}, nil
}

func decodeSection(data []byte) ([]Command, error) {
	in, err := parse[struct {
		Seq           int64     `json:"chain_seq"`
		TenderID      uuid.UUID `json:"tender_id"`
		DeliverableID uuid.UUID `json:"deliverable_id"`
		SectionID     uuid.UUID `json:"section_id"`
		SectionState  string    `json:"section_state"`
		OccurredAt    time.Time `json:"occurred_at"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.Seq < 1 || in.TenderID == uuid.Nil || in.DeliverableID == uuid.Nil || in.SectionID == uuid.Nil ||
		in.SectionState == "" || in.OccurredAt.IsZero() {
		return nil, invalid("a required Section field is missing")
	}
	return []Command{Section{
		SectionID: in.SectionID, TenderID: in.TenderID, DeliverableID: in.DeliverableID, SectionState: in.SectionState,
		OccurredAt: in.OccurredAt.UTC(), Seq: in.Seq,
	}}, nil
}

// decodeRecord makes the row of LLD §2.2 item 6: its id, time and kind come from the field each type names.
func decodeRecord(eventType string, data []byte) ([]Command, error) {
	in, err := parse[struct {
		Seq           int64      `json:"chain_seq"`
		TenderID      uuid.UUID  `json:"tender_id"`
		SubmissionID  uuid.UUID  `json:"submission_id"`
		ResponseID    uuid.UUID  `json:"response_id"`
		DecisionID    uuid.UUID  `json:"decision_id"`
		ArtifactID    uuid.UUID  `json:"artifact_id"`
		DeliverableID *uuid.UUID `json:"deliverable_id"`
		Kind          *string    `json:"kind"`
		State         *string    `json:"state"`
		SentAt        *time.Time `json:"sent_at"`
		ReceivedAt    *time.Time `json:"received_at"`
		OccurredAt    *time.Time `json:"occurred_at"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.Seq < 1 || in.TenderID == uuid.Nil {
		return nil, invalid("tender_id or chain_seq is missing")
	}
	rec := Record{TenderID: in.TenderID, Seq: in.Seq}
	var at *time.Time
	switch eventType {
	case "TenderSubmissionIssued":
		rec.RecordID, rec.RecordType, rec.Kind, at = in.SubmissionID, RecordSubmission, in.Kind, in.SentAt
	case "TenderSubmissionResponseReceived":
		rec.RecordID, rec.RecordType, rec.Kind, at = in.ResponseID, RecordResponse, in.Kind, in.ReceivedAt
	case "TenderDecisionRecorded":
		rec.RecordID, rec.RecordType, rec.Kind, rec.State, at = in.DecisionID, RecordDecision, in.Kind, in.State, in.OccurredAt
		rec.DeliverableID = in.DeliverableID
	default:
		if in.DeliverableID == nil {
			return nil, invalid("deliverable_id is missing")
		}
		state := StateSealed
		rec.RecordID, rec.RecordType, rec.State, at = in.ArtifactID, RecordApproval, &state, in.OccurredAt
		rec.DeliverableID = in.DeliverableID
	}
	if rec.RecordID == uuid.Nil || at == nil || at.IsZero() {
		return nil, invalid("the record id or its time is missing")
	}
	rec.OccurredAt = at.UTC()
	return []Command{rec}, nil
}

func decodeOutcome(data []byte) ([]Command, error) {
	in, err := parse[struct {
		TenderID          uuid.UUID         `json:"tender_id"`
		OutcomeID         uuid.UUID         `json:"outcome_id"`
		ClientID          *uuid.UUID        `json:"client_id"`
		Sector            *string           `json:"sector"`
		Region            *string           `json:"region"`
		FinalState        string            `json:"final_state"`
		SubmittedAt       *time.Time        `json:"submitted_at"`
		ClosedOn          string            `json:"closed_on"`
		ReasonCategory    *string           `json:"reason_category"`
		EstimatedValue    *string           `json:"estimated_value"`
		AwardedValue      *string           `json:"awarded_value"`
		Currency          *string           `json:"currency"`
		BidCostHours      *string           `json:"bid_cost_hours"`
		BidCostAmount     *string           `json:"bid_cost_amount"`
		BidCostCurrency   *string           `json:"bid_cost_currency"`
		BidCostByCategory map[string]string `json:"bid_cost_by_category"`
		WithdrawnBy       *string           `json:"withdrawn_by"`
		Competitors       []Competitor      `json:"competitors"`
		Restricted        bool              `json:"restricted"`
		RecordVersion     int64             `json:"record_version"`
		Seq               int64             `json:"chain_seq"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.TenderID == uuid.Nil || in.OutcomeID == uuid.Nil || in.Seq < 1 || in.FinalState == "" {
		return nil, invalid("a required outcome field is missing")
	}
	closedOn, err := time.Parse(time.DateOnly, in.ClosedOn)
	if err != nil {
		return nil, invalid("closed_on is not a date")
	}
	for name, v := range map[string]*string{
		"estimated_value": in.EstimatedValue, "awarded_value": in.AwardedValue, "bid_cost_hours": in.BidCostHours,
		"bid_cost_amount": in.BidCostAmount,
	} {
		if err := decimalOK(name, v); err != nil {
			return nil, err
		}
	}
	for category, amount := range in.BidCostByCategory {
		if err := decimalOK("bid_cost_by_category."+category, &amount); err != nil {
			return nil, err
		}
	}
	for _, c := range in.Competitors {
		if err := decimalOK("a competitor price", c.Price); err != nil {
			return nil, err
		}
	}
	if in.BidCostByCategory == nil {
		in.BidCostByCategory = map[string]string{}
	}
	if in.Competitors == nil {
		in.Competitors = []Competitor{}
	}
	cmds := []Command{Outcome{
		OutcomeID: in.OutcomeID, TenderID: in.TenderID, FinalState: in.FinalState, ClientID: in.ClientID, Sector: in.Sector,
		Region: in.Region, Currency: in.Currency, ReasonCategory: in.ReasonCategory, EstimatedValue: in.EstimatedValue,
		AwardedValue: in.AwardedValue, BidCostHours: in.BidCostHours, BidCostAmount: in.BidCostAmount,
		BidCostCurrency: in.BidCostCurrency, BidCostByCategory: in.BidCostByCategory, WithdrawnBy: in.WithdrawnBy,
		SubmittedAt: utc(in.SubmittedAt), ClosedOn: closedOn, Competitors: in.Competitors, Restricted: in.Restricted,
		RecordVersion: in.RecordVersion, Seq: in.Seq,
	}}
	return withRestricted(cmds, in.Restricted, in.TenderID), nil
}

func decodeRates(data []byte) ([]Command, error) {
	in, err := parse[struct {
		BaseCurrency    *string `json:"base_currency"`
		SettingsVersion *int64  `json:"settings_version"`
		Rates           *[]Rate `json:"rates"`
	}](data)
	if err != nil {
		return nil, err
	}
	if in.SettingsVersion == nil || in.Rates == nil {
		return nil, invalid("settings_version or rates is missing")
	}
	if in.BaseCurrency != nil && !currencyPattern.MatchString(*in.BaseCurrency) {
		return nil, invalid("base_currency is not a currency code")
	}
	for _, r := range *in.Rates {
		if !currencyPattern.MatchString(r.Currency) || !decimalPattern.MatchString(r.Rate) {
			return nil, invalid("a rate has a bad currency or value")
		}
		if _, err := time.Parse(time.DateOnly, r.AsOf); err != nil {
			return nil, invalid("a rate has a bad as_of date")
		}
	}
	return []Command{ExchangeRates{BaseCurrency: in.BaseCurrency, Rates: *in.Rates, SettingsVersion: *in.SettingsVersion}}, nil
}

func decodeWorkflow(eventType string, eventTime time.Time, data []byte) ([]Command, error) {
	reason, isEnd := taskEnds[eventType]
	switch eventType {
	case "WorkflowTaskCreated", "WorkflowTaskClaimed", "WorkflowTaskReassigned":
	default:
		if !isEnd {
			return nil, fmt.Errorf("%w: %s", ErrUnknownType, eventType)
		}
	}
	in, err := parse[struct {
		SubjectID       string      `json:"subject_id"`
		BusinessKey     string      `json:"business_key"`
		TaskID          uuid.UUID   `json:"task_id"`
		NodeKey         string      `json:"node_key"`
		DepartmentID    uuid.UUID   `json:"department_id"`
		AssigneeUserIDs []uuid.UUID `json:"assignee_user_ids"`
		DueAt           *time.Time  `json:"due_at"`
		ClaimedBy       *uuid.UUID  `json:"claimed_by_user_id"`
		OldUserID       *uuid.UUID  `json:"old_user_id"`
		NewUserID       *uuid.UUID  `json:"new_user_id"`
	}](data)
	if err != nil {
		return nil, err
	}
	tenderID, err := uuid.Parse(in.SubjectID)
	if err != nil {
		return nil, fmt.Errorf("%w: subject_id is not a Tender id", ErrNotTender)
	}
	stageID, err := uuid.Parse(in.BusinessKey)
	if err != nil {
		return nil, fmt.Errorf("%w: business_key is not a Stage id", ErrNotTender)
	}
	if in.TaskID == uuid.Nil || in.NodeKey == "" || in.DepartmentID == uuid.Nil {
		return nil, invalid("task_id, node_key or department_id is missing")
	}
	if in.AssigneeUserIDs == nil {
		in.AssigneeUserIDs = []uuid.UUID{}
	}
	task := Task{
		TaskID: in.TaskID, TenderID: tenderID, StageID: stageID, NodeKey: in.NodeKey, DepartmentID: in.DepartmentID,
		AssigneeUserIDs: in.AssigneeUserIDs,
	}
	switch eventType {
	case "WorkflowTaskCreated":
		return []Command{TaskCreated{Task: task, DueAt: utc(in.DueAt)}}, nil
	case "WorkflowTaskClaimed":
		if in.ClaimedBy == nil {
			return nil, invalid("claimed_by_user_id is missing")
		}
		return []Command{TaskClaimed{Task: task, ClaimedBy: *in.ClaimedBy}}, nil
	case "WorkflowTaskReassigned":
		if in.NewUserID == nil {
			return nil, invalid("new_user_id is missing")
		}
		return []Command{TaskReassigned{Task: task, OldUserID: in.OldUserID, NewUserID: *in.NewUserID}}, nil
	}
	return []Command{TaskEnded{Task: task, Reason: reason, At: eventTime}}, nil
}
