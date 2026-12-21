package report

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func TestDecoderKeepsTheFirstColumnItCannotRead(t *testing.T) {
	var d decoder

	assert.Equal(t, "12.50", d.amount("first", "12.50").FloatString(2))
	assert.NoError(t, d.err)
	assert.Nil(t, d.amount("second", "twelve"))
	d.key(json.RawMessage(`{`))

	require.Error(t, d.err)
	assert.ErrorContains(t, d.err, "second")
	assert.NotContains(t, d.err.Error(), "group key", "a later failure leaves the first standing")
}

func TestDecoderReadsAGroupKeyWithTheColumnsTheGroupingUses(t *testing.T) {
	var d decoder
	id := uuid.New()

	k := d.key(json.RawMessage(`{"client_id":"` + id.String() + `","sector":null,"region":"emea"}`))

	require.NoError(t, d.err)
	assert.Equal(t, id, *k.ClientID)
	assert.Nil(t, k.Sector)
	assert.Equal(t, "emea", *k.Region)
}

func TestGrantedListsTheGrantedTendersAsTextAndNeverNil(t *testing.T) {
	id := uuid.New()

	assert.Equal(t, []string{id.String()}, granted(port.ReportFilter{Granted: []uuid.UUID{id}}))
	assert.NotNil(t, granted(port.ReportFilter{}))
}
