package view

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
)

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	return e.Code
}

func TestARequestWithNoParametersReadsTheReadersOwnFirstPage(t *testing.T) {
	req, err := ParseWorkloadRequest(url.Values{})

	require.NoError(t, err)
	assert.Nil(t, req.Department)
	assert.Equal(t, 0, req.Offset)
	assert.Equal(t, DefaultLimit, req.Limit)
}

func TestARequestTakesADepartmentALimitAndACursor(t *testing.T) {
	dept := uuid.New()

	req, err := ParseWorkloadRequest(url.Values{"department_id": {dept.String()}, "limit": {"100"}, "cursor": {cursorOf(250)}})

	require.NoError(t, err)
	assert.Equal(t, dept, *req.Department)
	assert.Equal(t, 100, req.Limit)
	assert.Equal(t, 250, req.Offset)
}

func TestAParameterOutOfRangeOrMalformedIsRefused(t *testing.T) {
	for name, q := range map[string]url.Values{
		"limit zero":         {"limit": {"0"}},
		"limit over the max": {"limit": {"101"}},
		"limit text":         {"limit": {"many"}},
		"department":         {"department_id": {"not-a-uuid"}},
		"unknown parameter":  {"status": {"READY"}},
		"repeated limit":     {"limit": {"5", "6"}},
		"empty department":   {"department_id": {""}},
	} {
		_, err := ParseWorkloadRequest(q)

		assert.Equal(t, errcode.ValidationFailed, codeOf(t, err), name)
	}
}

func TestACursorThatIsNotOneOfOursIsInvalid(t *testing.T) {
	for name, cursor := range map[string]string{
		"not base64":     "%%%",
		"not json":       base64.RawURLEncoding.EncodeToString([]byte("nope")),
		"negative":       cursorOf(-1),
		"past the cap":   cursorOf(MaxItems + 1),
		"unknown field":  base64.RawURLEncoding.EncodeToString([]byte(`{"o":1,"x":2}`)),
		"missing offset": base64.RawURLEncoding.EncodeToString([]byte(`{}`)),
		"too long":       strings.Repeat("a", 1025),
	} {
		_, err := ParseWorkloadRequest(url.Values{"cursor": {cursor}})

		assert.Equal(t, errcode.InvalidCursor, codeOf(t, err), name)
	}
}

func cursorOf(offset int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(`{"o":` + strconv.Itoa(offset) + `}`))
}

func at(h int) *time.Time {
	v := time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC)
	return &v
}

func task(id string, due *time.Time) WorkloadItem {
	return WorkloadItem{TaskID: uuid.MustParse(id), DueAt: due}
}

func TestTasksAreOrderedByDueDateWithNoDueDateLastThenByTaskID(t *testing.T) {
	a, b, c, d := "00000000-0000-0000-0000-00000000000a", "00000000-0000-0000-0000-00000000000b", "00000000-0000-0000-0000-00000000000c", "00000000-0000-0000-0000-00000000000d"
	items := []WorkloadItem{task(d, nil), task(c, at(9)), task(b, nil), task(a, at(9)), task(d, at(8))}

	Sort(items)

	var got []string
	for _, i := range items {
		got = append(got, i.TaskID.String()[35:]+":"+dueOf(i))
	}
	assert.Equal(t, []string{"d:8", "a:9", "c:9", "b:-", "d:-"}, got)
}

func dueOf(i WorkloadItem) string {
	if i.DueAt == nil {
		return "-"
	}
	return strconv.Itoa(i.DueAt.Hour())
}

func numbered(n int) []WorkloadItem {
	items := make([]WorkloadItem, n)
	for i := range items {
		items[i] = WorkloadItem{TaskID: uuid.MustParse("00000000-0000-0000-0000-" + strings.Repeat("0", 9) + strconv.Itoa(100+i)), NodeKey: strconv.Itoa(i)}
	}
	return items
}

func TestAPageIsTheSliceTheOffsetAndLimitAskForWithTheNextCursor(t *testing.T) {
	asOf := *at(7)
	first := NewPage(asOf, numbered(120), false, WorkloadRequest{Limit: 50})

	require.Len(t, first.Items, 50)
	assert.Equal(t, "0", first.Items[0].NodeKey)
	require.NotNil(t, first.NextCursor)
	assert.Equal(t, asOf, first.AsOf)
	assert.False(t, first.Truncated)

	next, err := ParseWorkloadRequest(url.Values{"cursor": {*first.NextCursor}, "limit": {"50"}})
	require.NoError(t, err)
	second := NewPage(asOf, numbered(120), false, next)
	assert.Equal(t, "50", second.Items[0].NodeKey)
	require.NotNil(t, second.NextCursor)

	last, err := ParseWorkloadRequest(url.Values{"cursor": {*second.NextCursor}, "limit": {"50"}})
	require.NoError(t, err)
	final := NewPage(asOf, numbered(120), true, last)
	assert.Len(t, final.Items, 20)
	assert.Nil(t, final.NextCursor, "the last page has no cursor")
	assert.True(t, final.Truncated)
}

func TestAPagePastTheEndOrOfNothingIsAnEmptyListNotNull(t *testing.T) {
	past := NewPage(*at(7), numbered(3), false, WorkloadRequest{Offset: 100, Limit: 50})
	none := NewPage(*at(7), nil, false, WorkloadRequest{Limit: 50})

	for _, p := range []WorkloadPage{past, none} {
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		assert.Contains(t, string(raw), `"items":[]`)
		assert.Contains(t, string(raw), `"next_cursor":null`)
	}
}

func TestAnItemCarriesHoldersOnlyInADepartmentsList(t *testing.T) {
	lead := uuid.New()
	own := WorkloadItem{TaskID: uuid.New(), NodeKey: "n"}
	dept := WorkloadItem{TaskID: uuid.New(), NodeKey: "n", Holders: &Holders{AssigneeUserIDs: []uuid.UUID{lead}, LeadUserID: &lead}}

	ownJSON, err := json.Marshal(own)
	require.NoError(t, err)
	deptJSON, err := json.Marshal(dept)
	require.NoError(t, err)

	assert.NotContains(t, string(ownJSON), "assignee_user_ids")
	assert.Contains(t, string(ownJSON), `"status":null`)
	assert.Contains(t, string(deptJSON), `"assignee_user_ids":["`+lead.String()+`"]`)
	assert.Contains(t, string(deptJSON), `"lead_user_id":"`+lead.String()+`"`)
}
