package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestOSSourceReadsTheEnvironment(t *testing.T) {
	t.Setenv("TR_CONFIG_TEST", "yes")

	v, ok := OSSource()("TR_CONFIG_TEST")
	assert.True(t, ok)
	assert.Equal(t, "yes", v)
	_, ok = OSSource()("TR_CONFIG_TEST_UNSET")
	assert.False(t, ok)
}

func TestReaderReportsMissingAndInvalidVariablesSorted(t *testing.T) {
	r := &reader{src: MapSource(map[string]string{"N": "x", "D": "1h", "F": "-1", "B": "1"})}

	r.required("Z_MISSING", true)
	r.required("A_MISSING", true)
	r.required("OPTIONAL", false)
	r.integer("N", 1)
	r.float("F", 1)
	assert.Equal(t, time.Hour, r.duration("D", time.Second))
	assert.True(t, r.boolean("B", false))
	err := r.err()

	assert.ErrorContains(t, err, "missing required variables: A_MISSING, Z_MISSING")
	assert.ErrorContains(t, err, "invalid variables: F (a non-negative number), N (a non-negative integer)")
}

func TestReaderHasNoErrorWhenNothingFailed(t *testing.T) {
	r := &reader{src: MapSource(nil)}

	assert.Equal(t, int32(7), r.conns("C", 7))
	assert.Equal(t, 0.5, r.float("F", 0.5))
	assert.NoError(t, r.err())
}
