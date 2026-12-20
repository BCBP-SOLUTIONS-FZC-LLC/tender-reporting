package readmodel

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func decodeItem(t *testing.T, kind string, v map[string]any) []Command {
	t.Helper()
	cmds, err := DecodeExportItem(kind, raw(t, v))
	require.NoError(t, err)
	return cmds
}

func tenderItem(extra map[string]any) map[string]any {
	p := map[string]any{
		"tender_id": tenderID, "chain_seq": 9, "state": "held", "held_from_state": "active", "state_changed_at": "2026-12-01T10:00:00Z",
		"terminal_at": nil, "client_id": clientID, "sector": "energy", "region": "emea", "estimated_value": "1500.50",
		"estimated_value_currency": "USD", "bd_owner_user_id": ownerID, "submission_deadline": "2026-12-02T11:30:00Z",
		"received_at": "2026-11-20T08:00:00Z", "restricted": false, "shared_department_ids": []uuid.UUID{deptA, deptB},
		"departments_version": 4,
	}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

func TestExportKindsListEveryKindOfTheContract(t *testing.T) {
	assert.Equal(t, []string{"tender", "deliverable", "section", "record", "outcome", "exchange_rates"}, ExportKinds)
}

func TestDecodeExportTenderItemMakesEveryGroupAtItsChainSequence(t *testing.T) {
	cmds := decodeItem(t, "tender", tenderItem(nil))

	require.Len(t, cmds, 4)
	assert.Equal(t, TenderState{TenderID: tenderID, Seq: 9, State: "held", HeldFromState: ptr("active"), StateChangedAt: at}, cmds[0])
	assert.Equal(t, TenderDetails{
		TenderID: tenderID, Seq: 9, ClientID: &clientID, Sector: ptr("energy"), Region: ptr("emea"), EstimatedValue: ptr("1500.50"),
		Currency: ptr("USD"), BDOwnerUserID: &ownerID, SubmissionDeadline: &later,
	}, cmds[1])
	assert.Equal(t, TenderDepartments{TenderID: tenderID, Seq: 9, Version: 4, SharedDepartmentIDs: []uuid.UUID{deptA, deptB}}, cmds[2])
	assert.Equal(t, TenderReceived{TenderID: tenderID, ReceivedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)}, cmds[3])
}

func TestDecodeExportTenderItemRestrictsWhenFlaggedAndTakesNullDetails(t *testing.T) {
	cmds := decodeItem(t, "tender", tenderItem(map[string]any{
		"restricted": true, "held_from_state": nil, "client_id": nil, "estimated_value": nil, "shared_department_ids": []uuid.UUID{},
		"terminal_at": "2026-12-05T00:00:00Z",
	}))

	require.Len(t, cmds, 5)
	assert.Equal(t, TenderRestricted{TenderID: tenderID}, cmds[4])
	state := cmds[0].(TenderState)
	assert.Nil(t, state.HeldFromState)
	assert.NotNil(t, state.TerminalAt)
	assert.Nil(t, cmds[1].(TenderDetails).ClientID)
	assert.Equal(t, []uuid.UUID{}, cmds[2].(TenderDepartments).SharedDepartmentIDs)
}

func TestDecodeExportDeliverableSectionAndOutcomeItemsDecodeAsTheirEvents(t *testing.T) {
	deliverable := decodeItem(t, "deliverable", map[string]any{
		"chain_seq": 5, "tender_id": tenderID, "deliverable_id": delivID, "stage_id": stageID, "deliverable_key": "k",
		"owning_department_id": deptA, "state": "approved", "record_version": 2, "occurred_at": "2026-12-01T10:00:00Z",
	})
	section := decodeItem(t, "section", map[string]any{
		"chain_seq": 5, "tender_id": tenderID, "deliverable_id": delivID, "section_id": sectionID, "section_state": "reviewed",
		"occurred_at": "2026-12-01T10:00:00Z",
	})
	outcome := decodeItem(t, "outcome", map[string]any{
		"tender_id": tenderID, "outcome_id": recordID, "chain_seq": 3, "final_state": "won", "closed_on": "2026-12-01", "restricted": true,
	})

	assert.IsType(t, Deliverable{}, deliverable[0])
	assert.Equal(t, int64(5), deliverable[0].(Deliverable).Seq)
	assert.Equal(t, Section{SectionID: sectionID, TenderID: tenderID, DeliverableID: delivID, SectionState: "reviewed", OccurredAt: at, Seq: 5}, section[0])
	require.Len(t, outcome, 2)
	assert.IsType(t, Outcome{}, outcome[0])
	assert.Equal(t, TenderRestricted{TenderID: tenderID}, outcome[1])
}

func TestDecodeExportRecordItemsTakeTheirTypeFromTheItem(t *testing.T) {
	for _, recordType := range []string{RecordSubmission, RecordResponse, RecordDecision, RecordApproval} {
		cmds := decodeItem(t, "record", map[string]any{
			"record_type": recordType, "record_id": recordID, "tender_id": tenderID, "chain_seq": 8, "occurred_at": "2026-12-01T10:00:00Z",
			"deliverable_id": delivID, "kind": "rfp", "state": "sealed",
		})

		require.Len(t, cmds, 1, recordType)
		assert.Equal(t, Record{
			RecordID: recordID, RecordType: recordType, TenderID: tenderID, DeliverableID: &delivID, Kind: ptr("rfp"), State: ptr("sealed"),
			OccurredAt: at, Seq: 8,
		}, cmds[0], recordType)
	}
}

func TestDecodeExportApprovalRecordWithNoStateIsSealed(t *testing.T) {
	cmds := decodeItem(t, "record", map[string]any{
		"record_type": "approval", "record_id": recordID, "tender_id": tenderID, "chain_seq": 8, "occurred_at": "2026-12-01T10:00:00Z",
		"deliverable_id": delivID,
	})

	assert.Equal(t, ptr(StateSealed), cmds[0].(Record).State)
}

func TestDecodeExportExchangeRatesItemOfATenantWithNoSettingsWritesARowWithNoBaseCurrency(t *testing.T) {
	cmds := decodeItem(t, "exchange_rates", map[string]any{"base_currency": nil, "rates": []any{}, "settings_version": 0, "changed_at": nil})

	assert.Equal(t, []Command{ExchangeRates{Rates: []Rate{}, SettingsVersion: 0}}, cmds)
}

func TestDecodeExportRefusesAnItemThatFailsItsSchema(t *testing.T) {
	cases := map[string]map[string]any{
		"tender":         tenderItem(map[string]any{"chain_seq": 0}),
		"deliverable":    {"chain_seq": 1},
		"section":        {"chain_seq": 1},
		"outcome":        {"chain_seq": 1},
		"exchange_rates": {"rates": []any{}},
	}
	for kind, item := range cases {
		_, err := DecodeExportItem(kind, raw(t, item))
		assert.ErrorIs(t, err, ErrInvalidPayload, kind)
	}
	for name, item := range map[string]map[string]any{
		"no state":            tenderItem(map[string]any{"state": ""}),
		"no state time":       tenderItem(map[string]any{"state_changed_at": nil}),
		"no receipt time":     tenderItem(map[string]any{"received_at": nil}),
		"no departments":      tenderItem(map[string]any{"shared_department_ids": nil}),
		"a bad decimal value": tenderItem(map[string]any{"estimated_value": "lots"}),
	} {
		_, err := DecodeExportItem("tender", raw(t, item))
		assert.ErrorIs(t, err, ErrInvalidPayload, name)
	}
	for name, item := range map[string]map[string]any{
		"an unknown record type": {"record_type": "memo", "record_id": recordID, "tender_id": tenderID, "chain_seq": 1, "occurred_at": "2026-12-01T10:00:00Z"},
		"no record id":           {"record_type": "decision", "tender_id": tenderID, "chain_seq": 1, "occurred_at": "2026-12-01T10:00:00Z"},
		"no time":                {"record_type": "decision", "record_id": recordID, "tender_id": tenderID, "chain_seq": 1},
		"no sequence":            {"record_type": "decision", "record_id": recordID, "tender_id": tenderID, "occurred_at": "2026-12-01T10:00:00Z"},
	} {
		_, err := DecodeExportItem("record", raw(t, item))
		assert.ErrorIs(t, err, ErrInvalidPayload, name)
	}
}

func TestDecodeExportRefusesNonJSONAndAnUnknownKind(t *testing.T) {
	_, err := DecodeExportItem("tender", []byte("[]"))
	assert.ErrorIs(t, err, ErrInvalidPayload)
	_, err = DecodeExportItem("record", []byte("nope"))
	assert.ErrorIs(t, err, ErrInvalidPayload)
	_, err = DecodeExportItem("memo", []byte("{}"))
	assert.ErrorIs(t, err, ErrUnknownType)
}

func openTask(extra map[string]any) OpenTask {
	m := map[string]any{
		"id": taskID, "subject_id": tenderID.String(), "business_key": stageID.String(), "node_key": "prep", "department_id": deptA,
		"status": "READY", "due_at": "2026-12-02T11:30:00Z",
		"assignments": []map[string]any{{"user_id": userOld, "is_lead": true}, {"user_id": userNew, "is_lead": false}},
	}
	for k, v := range extra {
		m[k] = v
	}
	return mustJSON[OpenTask](m)
}

func mustJSON[T any](v any) T {
	var out T
	b, err := json.Marshal(v)
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	if err != nil {
		panic(err)
	}
	return out
}

func TestOpenTaskCommandsCreateTheRowAndFillItsLead(t *testing.T) {
	cmds, ok := OpenTaskCommands(openTask(nil))

	require.True(t, ok)
	task := Task{TaskID: taskID, TenderID: tenderID, StageID: stageID, NodeKey: "prep", DepartmentID: deptA, AssigneeUserIDs: []uuid.UUID{userOld, userNew}}
	assert.Equal(t, []Command{TaskCreated{Task: task, DueAt: &later}, TaskLeadFilled{Task: task, LeadUserID: userOld}}, cmds)
}

func TestOpenTaskCommandsOfATaskWithNoLeadOrHolderCreateOnly(t *testing.T) {
	cmds, ok := OpenTaskCommands(openTask(map[string]any{"assignments": []any{}, "due_at": nil}))

	require.True(t, ok)
	require.Len(t, cmds, 1)
	created := cmds[0].(TaskCreated)
	assert.Equal(t, []uuid.UUID{}, created.AssigneeUserIDs)
	assert.Nil(t, created.DueAt)
}

func TestOpenTaskCommandsSkipATaskOfAnInstanceThatIsNotATender(t *testing.T) {
	_, ok := OpenTaskCommands(openTask(map[string]any{"subject_id": "TND-2026-04471"}))
	assert.False(t, ok)
	_, ok = OpenTaskCommands(openTask(map[string]any{"business_key": "stage-3"}))
	assert.False(t, ok)
}
