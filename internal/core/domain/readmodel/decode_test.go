package readmodel

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	tenderID  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	clientID  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000002")
	ownerID   = uuid.MustParse("0198c0a2-0000-7000-8000-000000000003")
	deptA     = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000a1")
	deptB     = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000a2")
	deptC     = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000a3")
	stageID   = uuid.MustParse("0198c0a2-0000-7000-8000-000000000010")
	delivID   = uuid.MustParse("0198c0a2-0000-7000-8000-000000000011")
	sectionID = uuid.MustParse("0198c0a2-0000-7000-8000-000000000012")
	recordID  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000013")
	taskID    = uuid.MustParse("0198c0a2-0000-7000-8000-000000000020")
	userOld   = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
	userNew   = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b2")

	at     = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	later  = time.Date(2026, 12, 2, 11, 30, 0, 0, time.UTC)
	evTime = time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
)

func raw(t *testing.T, v map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func decode(t *testing.T, stream Stream, eventType string, v map[string]any) []Command {
	t.Helper()
	cmds, err := Decode(stream, eventType, evTime, raw(t, v))
	require.NoError(t, err)
	return cmds
}

func ptr[T any](v T) *T { return &v }

// lifecycle is a lifecycle payload with every details field set.
func lifecycle(state string, extra map[string]any) map[string]any {
	p := map[string]any{
		"tender_id": tenderID, "chain_seq": 7, "state": state, "state_changed_at": "2026-12-01T10:00:00Z",
		"client_id": clientID, "sector": "energy", "region": "emea", "estimated_value": "1500.50",
		"estimated_value_currency": "USD", "bd_owner_user_id": ownerID, "submission_deadline": "2026-12-02T11:30:00Z",
		"restricted": false,
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func wantDetails() TenderDetails {
	return TenderDetails{
		TenderID: tenderID, Seq: 7, ClientID: &clientID, Sector: ptr("energy"), Region: ptr("emea"),
		EstimatedValue: ptr("1500.50"), Currency: ptr("USD"), BDOwnerUserID: &ownerID, SubmissionDeadline: &later,
	}
}

func TestDecodeLifecycleTypesMakeTheStateAndDetailsGroups(t *testing.T) {
	types := []string{
		"TenderAccepted", "TenderActivated", "TenderRevisionStarted", "TenderSubmitted", "TenderResumed", "TenderWon",
		"TenderContracted", "TenderLost", "TenderDeclined", "TenderRejected", "TenderWithdrawn", "TenderLapsed",
	}
	for _, typ := range types {
		cmds := decode(t, StreamTender, typ, lifecycle("won", map[string]any{"terminal_at": "2026-12-02T11:30:00Z"}))

		assert.Equal(t, []Command{
			TenderState{TenderID: tenderID, Seq: 7, State: "won", StateChangedAt: at, TerminalAt: &later},
			wantDetails(),
		}, cmds, typ)
	}
}

func TestDecodeTenderHeldCarriesTheStateHeldFrom(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderHeld", lifecycle("on_hold", map[string]any{"held_from_state": "active"}))

	assert.Equal(t, TenderState{TenderID: tenderID, Seq: 7, State: "on_hold", HeldFromState: ptr("active"), StateChangedAt: at}, cmds[0])
}

func TestDecodeTenderReceivedSetsReceivedAtOnceAndRestrictsWhenFlagged(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderReceived", lifecycle("received", map[string]any{
		"received_at": "2026-12-01T10:00:00Z", "restricted": true,
	}))

	assert.Equal(t, []Command{
		TenderState{TenderID: tenderID, Seq: 7, State: "received", StateChangedAt: at},
		wantDetails(),
		TenderReceived{TenderID: tenderID, ReceivedAt: at},
		TenderRestricted{TenderID: tenderID},
	}, cmds)
}

func TestDecodeDetailsChangedAbsentFieldsAreNull(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDetailsChanged", map[string]any{
		"tender_id": tenderID, "chain_seq": 9, "restricted": false, "sector": "rail",
	})

	assert.Equal(t, []Command{TenderDetails{TenderID: tenderID, Seq: 9, Sector: ptr("rail")}}, cmds)
}

func TestDecodeDetailsChangedRestrictedFlagIsAlsoCommanded(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDetailsChanged", map[string]any{"tender_id": tenderID, "chain_seq": 9, "restricted": true})

	assert.Equal(t, []Command{TenderDetails{TenderID: tenderID, Seq: 9}, TenderRestricted{TenderID: tenderID}}, cmds)
}

func TestDecodeTenderRestricted(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderRestricted", map[string]any{"tender_id": tenderID, "chain_seq": 12})

	assert.Equal(t, []Command{TenderRestricted{TenderID: tenderID}}, cmds)
}

func TestDecodeDepartmentsKeepsTheSharedOnes(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDepartmentsChanged", map[string]any{
		"tender_id": tenderID, "chain_seq": 4, "version": 3, "restricted": true,
		"departments": []map[string]any{
			{"department_id": deptA, "relation": "shared"}, {"department_id": deptB, "relation": "working"},
			{"department_id": deptC, "relation": "shared"},
		},
	})

	assert.Equal(t, []Command{
		TenderDepartments{TenderID: tenderID, Seq: 4, Version: 3, SharedDepartmentIDs: []uuid.UUID{deptA, deptC}},
		TenderRestricted{TenderID: tenderID},
	}, cmds)
}

func TestDecodeDepartmentsWithNoSharedDepartmentIsAnEmptyList(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDepartmentsChanged", map[string]any{
		"tender_id": tenderID, "chain_seq": 4, "version": 3, "restricted": false,
		"departments": []map[string]any{{"department_id": deptB, "relation": "working"}},
	})

	assert.Equal(t, []Command{TenderDepartments{TenderID: tenderID, Seq: 4, Version: 3, SharedDepartmentIDs: []uuid.UUID{}}}, cmds)
}

func TestDecodeDeliverableChanged(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDeliverableChanged", map[string]any{
		"chain_seq": 5, "tender_id": tenderID, "deliverable_id": delivID, "stage_id": stageID, "package_id": nil,
		"deliverable_key": "technical_offer", "owning_department_id": deptA, "contributing_department_ids": []uuid.UUID{deptB},
		"state": "in_review", "prepare_node_key": "prep", "review_node_key": nil, "approve_node_key": "appr",
		"owner_user_id": ownerID, "due_at": "2026-12-02T11:30:00Z", "record_version": 4, "occurred_at": "2026-12-01T10:00:00Z",
	})

	assert.Equal(t, []Command{Deliverable{
		DeliverableID: delivID, TenderID: tenderID, StageID: stageID, DeliverableKey: "technical_offer",
		OwningDepartmentID: deptA, ContributingDepartmentIDs: []uuid.UUID{deptB}, State: "in_review",
		PrepareNodeKey: ptr("prep"), ApproveNodeKey: ptr("appr"), OwnerUserID: &ownerID, DueAt: &later,
		RecordVersion: 4, OccurredAt: at, Seq: 5,
	}}, cmds)
}

func TestDecodeDeliverableAbandonedCarriesTheStageAndTheOwningDepartment(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderDeliverableAbandoned", map[string]any{
		"chain_seq": 6, "tender_id": tenderID, "deliverable_id": delivID, "stage_id": stageID,
		"owning_department_id": deptA, "occurred_at": "2026-12-01T10:00:00Z",
	})

	assert.Equal(t, []Command{DeliverableAbandoned{
		DeliverableID: delivID, TenderID: tenderID, StageID: stageID, OwningDepartmentID: deptA, OccurredAt: at, Seq: 6,
	}}, cmds)
}

func TestDecodeSectionEvents(t *testing.T) {
	for _, typ := range []string{"TenderSectionSubmitted", "TenderSectionReviewed", "TenderSectionReturned"} {
		cmds := decode(t, StreamTender, typ, map[string]any{
			"chain_seq": 8, "tender_id": tenderID, "deliverable_id": delivID, "section_id": sectionID,
			"section_state": "in_review", "occurred_at": "2026-12-01T10:00:00Z",
		})

		assert.Equal(t, []Command{Section{
			SectionID: sectionID, TenderID: tenderID, DeliverableID: delivID, SectionState: "in_review", OccurredAt: at, Seq: 8,
		}}, cmds, typ)
	}
}

func TestDecodeRecordsTakeTheirTypeFromTheEventType(t *testing.T) {
	cases := map[string]struct {
		payload map[string]any
		want    Record
	}{
		"TenderSubmissionIssued": {
			map[string]any{
				"chain_seq": 2, "tender_id": tenderID, "submission_id": recordID, "kind": "main_offer",
				"sent_at": "2026-12-01T10:00:00Z", "occurred_at": "2026-12-03T09:00:00Z",
			},
			Record{RecordID: recordID, RecordType: RecordSubmission, TenderID: tenderID, Kind: ptr("main_offer"), OccurredAt: at, Seq: 2},
		},
		"TenderSubmissionResponseReceived": {
			map[string]any{
				"chain_seq": 2, "tender_id": tenderID, "response_id": recordID, "kind": "award",
				"received_at": "2026-12-01T10:00:00Z", "occurred_at": "2026-12-03T09:00:00Z",
			},
			Record{RecordID: recordID, RecordType: RecordResponse, TenderID: tenderID, Kind: ptr("award"), OccurredAt: at, Seq: 2},
		},
		"TenderDecisionRecorded": {
			map[string]any{
				"chain_seq": 2, "tender_id": tenderID, "decision_id": recordID, "kind": "bid", "state": "sealed",
				"deliverable_id": delivID, "occurred_at": "2026-12-01T10:00:00Z",
			},
			Record{
				RecordID: recordID, RecordType: RecordDecision, TenderID: tenderID, DeliverableID: &delivID, Kind: ptr("bid"),
				State: ptr("sealed"), OccurredAt: at, Seq: 2,
			},
		},
		"TenderDeliverableApproved": {
			map[string]any{
				"chain_seq": 2, "tender_id": tenderID, "deliverable_id": delivID, "artifact_id": recordID,
				"occurred_at": "2026-12-01T10:00:00Z",
			},
			Record{
				RecordID: recordID, RecordType: RecordApproval, TenderID: tenderID, DeliverableID: &delivID,
				State: ptr(StateSealed), OccurredAt: at, Seq: 2,
			},
		},
	}
	for typ, c := range cases {
		cmds := decode(t, StreamTender, typ, c.payload)

		assert.Equal(t, []Command{c.want}, cmds, typ)
	}
}

func outcomePayload(extra map[string]any) map[string]any {
	p := map[string]any{
		"tender_id": tenderID, "outcome_id": recordID, "final_state": "withdrawn", "closed_on": "2026-12-01",
		"restricted": false, "record_version": 3, "chain_seq": 11, "occurred_at": "2026-12-01T10:00:00Z",
		"client_id": clientID, "sector": "energy", "region": "emea", "currency": "USD", "reason_category": nil,
		"estimated_value": "100.00", "awarded_value": nil, "bid_cost_hours": "12.50", "bid_cost_amount": "900.00",
		"bid_cost_currency": "EUR", "bid_cost_by_category": map[string]string{"travel": "400.00", "legal": "500.00"},
		"withdrawn_by": "counterparty", "submitted_at": "2026-12-02T11:30:00Z",
		"competitors": []map[string]any{{"name": "Acme", "price": "50.00", "currency": "EUR", "rank": 2}, {"name": "Bolt"}},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestDecodeOutcomeKeepsTheBidCostCurrencyCategoriesAndWhoWithdrew(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderOutcomeRecorded", outcomePayload(nil))

	assert.Equal(t, []Command{Outcome{
		OutcomeID: recordID, TenderID: tenderID, FinalState: "withdrawn", ClientID: &clientID, Sector: ptr("energy"),
		Region: ptr("emea"), Currency: ptr("USD"), EstimatedValue: ptr("100.00"), BidCostHours: ptr("12.50"),
		BidCostAmount: ptr("900.00"), BidCostCurrency: ptr("EUR"),
		BidCostByCategory: map[string]string{"travel": "400.00", "legal": "500.00"}, WithdrawnBy: ptr("counterparty"),
		SubmittedAt: &later, ClosedOn: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		Competitors:   []Competitor{{Name: "Acme", Price: ptr("50.00"), Currency: ptr("EUR"), Rank: ptr(2)}, {Name: "Bolt"}},
		RecordVersion: 3, Seq: 11,
	}}, cmds)
}

func TestDecodeOutcomeWithoutCategoriesHoldsAnEmptyObjectAndRestrictsWhenFlagged(t *testing.T) {
	p := outcomePayload(map[string]any{"restricted": true, "competitors": []any{}})
	delete(p, "bid_cost_by_category")

	cmds := decode(t, StreamTender, "TenderOutcomeRecorded", p)

	require.Len(t, cmds, 2)
	assert.Equal(t, map[string]string{}, cmds[0].(Outcome).BidCostByCategory)
	assert.True(t, cmds[0].(Outcome).Restricted)
	assert.Equal(t, []Competitor{}, cmds[0].(Outcome).Competitors)
	assert.Equal(t, TenderRestricted{TenderID: tenderID}, cmds[1])
}

func TestDecodeExchangeRatesDropsChangedAt(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderTenantExchangeRatesChanged", map[string]any{
		"base_currency": "USD", "settings_version": 6, "changed_at": "2026-12-01T10:00:00Z",
		"rates": []map[string]any{{"currency": "EUR", "rate": "1.0850000000", "as_of": "2026-12-01"}},
	})

	assert.Equal(t, []Command{ExchangeRates{
		BaseCurrency: ptr("USD"), SettingsVersion: 6, Rates: []Rate{{Currency: "EUR", Rate: "1.0850000000", AsOf: "2026-12-01"}},
	}}, cmds)
}

func TestDecodeExchangeRatesWithNoBaseCurrencyAndNoRates(t *testing.T) {
	cmds := decode(t, StreamTender, "TenderTenantExchangeRatesChanged", map[string]any{
		"base_currency": nil, "settings_version": 0, "changed_at": nil, "rates": []any{},
	})

	assert.Equal(t, []Command{ExchangeRates{Rates: []Rate{}}}, cmds)
}

func taskPayload(extra map[string]any) map[string]any {
	p := map[string]any{
		"workflow_instance_id": uuid.New(), "subject_id": tenderID.String(), "business_key": stageID.String(), "task_id": taskID,
		"node_key": "prep", "department_id": deptA, "assignee_user_ids": []uuid.UUID{userOld},
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func wantTask() Task {
	return Task{TaskID: taskID, TenderID: tenderID, StageID: stageID, NodeKey: "prep", DepartmentID: deptA, AssigneeUserIDs: []uuid.UUID{userOld}}
}

func TestDecodeTaskCreated(t *testing.T) {
	cmds := decode(t, StreamWorkflow, "WorkflowTaskCreated", taskPayload(map[string]any{"due_at": "2026-12-02T11:30:00Z"}))

	assert.Equal(t, []Command{TaskCreated{Task: wantTask(), DueAt: &later}}, cmds)
}

func TestDecodeTaskClaimedAndReassigned(t *testing.T) {
	claimed := decode(t, StreamWorkflow, "WorkflowTaskClaimed", taskPayload(map[string]any{"claimed_by_user_id": userNew}))
	reassigned := decode(t, StreamWorkflow, "WorkflowTaskReassigned", taskPayload(map[string]any{"old_user_id": userOld, "new_user_id": userNew}))
	noOld := decode(t, StreamWorkflow, "WorkflowTaskReassigned", taskPayload(map[string]any{"new_user_id": userNew}))

	assert.Equal(t, []Command{TaskClaimed{Task: wantTask(), ClaimedBy: userNew}}, claimed)
	assert.Equal(t, []Command{TaskReassigned{Task: wantTask(), OldUserID: &userOld, NewUserID: userNew}}, reassigned)
	assert.Equal(t, []Command{TaskReassigned{Task: wantTask(), NewUserID: userNew}}, noOld)
}

func TestDecodeTaskEndsCarryTheirReasonAndTheEventTime(t *testing.T) {
	reasons := map[string]string{
		"WorkflowTaskCompleted": EndCompleted, "WorkflowTaskDeferred": EndDeferred,
		"WorkflowTaskSuperseded": EndSuperseded, "WorkflowTaskFailed": EndFailed,
	}
	for typ, reason := range reasons {
		cmds := decode(t, StreamWorkflow, typ, taskPayload(nil))

		assert.Equal(t, []Command{TaskEnded{Task: wantTask(), Reason: reason, At: evTime}}, cmds, typ)
	}
}

func TestDecodeIgnoresATypeTheStreamDoesNotList(t *testing.T) {
	cases := []struct {
		stream Stream
		typ    string
	}{
		{StreamTender, "TenderSomethingNew"}, {StreamTender, "WorkflowTaskCreated"}, {StreamWorkflow, "TenderWon"},
		{StreamWorkflow, "WorkflowInstanceStarted"}, {Stream("other"), "TenderWon"},
	}
	for _, c := range cases {
		cmds, err := Decode(c.stream, c.typ, evTime, []byte(`{}`))

		assert.ErrorIs(t, err, ErrUnknownType, c.typ)
		assert.Nil(t, cmds)
	}
}

func TestDecodeRefusesPayloadsThatAreNotJSONObjects(t *testing.T) {
	tender := []string{
		"TenderWon", "TenderDetailsChanged", "TenderRestricted", "TenderDepartmentsChanged", "TenderDeliverableChanged",
		"TenderDeliverableAbandoned", "TenderSectionReturned", "TenderSubmissionIssued", "TenderOutcomeRecorded",
		"TenderTenantExchangeRatesChanged",
	}
	workflow := []string{"WorkflowTaskCreated", "WorkflowTaskFailed"}
	for _, typ := range tender {
		_, err := Decode(StreamTender, typ, evTime, []byte(`[`))
		assert.ErrorIs(t, err, ErrInvalidPayload, typ)
	}
	for _, typ := range workflow {
		_, err := Decode(StreamWorkflow, typ, evTime, []byte(`[`))
		assert.ErrorIs(t, err, ErrInvalidPayload, typ)
	}
}

func TestDecodeRefusesMissingSequencesAndDeliverables(t *testing.T) {
	cases := map[string]string{
		"TenderDetailsChanged":      `{"tender_id":"0198c0a2-0000-7000-8000-000000000001"}`,
		"TenderRestricted":          `{"tender_id":"0198c0a2-0000-7000-8000-000000000001"}`,
		"TenderDeliverableApproved": `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"artifact_id":"0198c0a2-0000-7000-8000-000000000013","occurred_at":"2026-12-01T10:00:00Z"}`,
		"TenderSubmissionIssued":    `{"chain_seq":1,"submission_id":"0198c0a2-0000-7000-8000-000000000013","sent_at":"2026-12-01T10:00:00Z"}`,
	}
	for typ, payload := range cases {
		_, err := Decode(StreamTender, typ, evTime, []byte(payload))

		assert.ErrorIs(t, err, ErrInvalidPayload, typ)
	}
}

func TestDecodeFillsAbsentListsWithEmptyOnes(t *testing.T) {
	deliverable := decode(t, StreamTender, "TenderDeliverableChanged", map[string]any{
		"chain_seq": 5, "tender_id": tenderID, "deliverable_id": delivID, "stage_id": stageID, "deliverable_key": "k",
		"owning_department_id": deptA, "state": "approved", "record_version": 1, "occurred_at": "2026-12-01T10:00:00Z",
	})
	p := outcomePayload(nil)
	delete(p, "competitors")
	outcome := decode(t, StreamTender, "TenderOutcomeRecorded", p)
	task := decode(t, StreamWorkflow, "WorkflowTaskCreated", map[string]any{
		"subject_id": tenderID.String(), "business_key": stageID.String(), "task_id": taskID, "node_key": "n", "department_id": deptA,
	})

	assert.Equal(t, []uuid.UUID{}, deliverable[0].(Deliverable).ContributingDepartmentIDs)
	assert.Equal(t, []Competitor{}, outcome[0].(Outcome).Competitors)
	assert.Equal(t, []uuid.UUID{}, task[0].(TaskCreated).AssigneeUserIDs)
}

func TestDecodeRefusesAPayloadThatFailsItsSchema(t *testing.T) {
	cases := map[string]struct {
		stream  Stream
		typ     string
		payload string
	}{
		"not json":                  {StreamTender, "TenderWon", `[`},
		"no tender":                 {StreamTender, "TenderWon", `{"chain_seq":1,"state":"won","state_changed_at":"2026-12-01T10:00:00Z"}`},
		"no sequence":               {StreamTender, "TenderRestricted", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001"}`},
		"zero sequence":             {StreamTender, "TenderRestricted", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":0}`},
		"no state":                  {StreamTender, "TenderWon", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"state_changed_at":"2026-12-01T10:00:00Z"}`},
		"no state time":             {StreamTender, "TenderWon", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"state":"won"}`},
		"bad decimal":               {StreamTender, "TenderDetailsChanged", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"estimated_value":"12,5"}`},
		"received without a time":   {StreamTender, "TenderReceived", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"state":"received","state_changed_at":"2026-12-01T10:00:00Z"}`},
		"departments without list":  {StreamTender, "TenderDepartmentsChanged", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"version":1}`},
		"department without id":     {StreamTender, "TenderDepartmentsChanged", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"version":1,"departments":[{"relation":"shared"}]}`},
		"deliverable without id":    {StreamTender, "TenderDeliverableChanged", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"state":"approved","occurred_at":"2026-12-01T10:00:00Z"}`},
		"deliverable without state": {StreamTender, "TenderDeliverableChanged", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"deliverable_id":"0198c0a2-0000-7000-8000-000000000011","occurred_at":"2026-12-01T10:00:00Z"}`},
		"abandoned without stage":   {StreamTender, "TenderDeliverableAbandoned", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"deliverable_id":"0198c0a2-0000-7000-8000-000000000011","occurred_at":"2026-12-01T10:00:00Z"}`},
		"section without id":        {StreamTender, "TenderSectionReturned", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"deliverable_id":"0198c0a2-0000-7000-8000-000000000011","section_state":"x","occurred_at":"2026-12-01T10:00:00Z"}`},
		"submission without id":     {StreamTender, "TenderSubmissionIssued", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"sent_at":"2026-12-01T10:00:00Z"}`},
		"submission without time":   {StreamTender, "TenderSubmissionIssued", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"submission_id":"0198c0a2-0000-7000-8000-000000000013"}`},
		"response without time":     {StreamTender, "TenderSubmissionResponseReceived", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"response_id":"0198c0a2-0000-7000-8000-000000000013"}`},
		"decision without id":       {StreamTender, "TenderDecisionRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"occurred_at":"2026-12-01T10:00:00Z"}`},
		"approval without artifact": {StreamTender, "TenderDeliverableApproved", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"occurred_at":"2026-12-01T10:00:00Z"}`},
		"outcome without id":        {StreamTender, "TenderOutcomeRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","chain_seq":1,"final_state":"won","closed_on":"2026-12-01"}`},
		"outcome bad date":          {StreamTender, "TenderOutcomeRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","outcome_id":"0198c0a2-0000-7000-8000-000000000013","chain_seq":1,"final_state":"won","closed_on":"yesterday"}`},
		"outcome bad amount":        {StreamTender, "TenderOutcomeRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","outcome_id":"0198c0a2-0000-7000-8000-000000000013","chain_seq":1,"final_state":"won","closed_on":"2026-12-01","bid_cost_amount":"abc"}`},
		"outcome bad category":      {StreamTender, "TenderOutcomeRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","outcome_id":"0198c0a2-0000-7000-8000-000000000013","chain_seq":1,"final_state":"won","closed_on":"2026-12-01","bid_cost_by_category":{"a":"x"}}`},
		"outcome bad price":         {StreamTender, "TenderOutcomeRecorded", `{"tender_id":"0198c0a2-0000-7000-8000-000000000001","outcome_id":"0198c0a2-0000-7000-8000-000000000013","chain_seq":1,"final_state":"won","closed_on":"2026-12-01","competitors":[{"name":"a","price":"x"}]}`},
		"rates without version":     {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"USD","rates":[]}`},
		"rates without list":        {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"USD","settings_version":1}`},
		"rate bad value":            {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"USD","settings_version":1,"rates":[{"currency":"EUR","rate":"x","as_of":"2026-12-01"}]}`},
		"rate bad date":             {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"USD","settings_version":1,"rates":[{"currency":"EUR","rate":"1","as_of":"soon"}]}`},
		"rate bad currency":         {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"USD","settings_version":1,"rates":[{"currency":"eur","rate":"1","as_of":"2026-12-01"}]}`},
		"base currency bad":         {StreamTender, "TenderTenantExchangeRatesChanged", `{"base_currency":"usd","settings_version":1,"rates":[]}`},
		"task without id":           {StreamWorkflow, "WorkflowTaskCreated", `{"subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`},
		"task without node":         {StreamWorkflow, "WorkflowTaskCreated", `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"0198c0a2-0000-7000-8000-000000000010","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`},
		"task without department":   {StreamWorkflow, "WorkflowTaskCreated", `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n"}`},
		"claim without claimer":     {StreamWorkflow, "WorkflowTaskClaimed", `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`},
		"reassign without new user": {StreamWorkflow, "WorkflowTaskReassigned", `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`},
	}
	for name, c := range cases {
		cmds, err := Decode(c.stream, c.typ, evTime, []byte(c.payload))

		assert.ErrorIs(t, err, ErrInvalidPayload, name)
		assert.Nil(t, cmds, name)
	}
}

func TestDecodeAnEngineTaskWhoseSubjectOrBusinessKeyIsNotAUUIDBelongsToAnotherWorkflow(t *testing.T) {
	for name, payload := range map[string]string{
		"subject":      `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"x","business_key":"0198c0a2-0000-7000-8000-000000000010","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`,
		"business key": `{"task_id":"0198c0a2-0000-7000-8000-000000000020","subject_id":"0198c0a2-0000-7000-8000-000000000001","business_key":"x","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`,
		"both empty":   `{"task_id":"0198c0a2-0000-7000-8000-000000000020","node_key":"n","department_id":"0198c0a2-0000-7000-8000-0000000000a1"}`,
	} {
		cmds, err := Decode(StreamWorkflow, "WorkflowTaskCreated", evTime, []byte(payload))

		assert.ErrorIs(t, err, ErrNotTender, name)
		assert.NotErrorIs(t, err, ErrInvalidPayload, name)
		assert.Nil(t, cmds, name)
	}
}
