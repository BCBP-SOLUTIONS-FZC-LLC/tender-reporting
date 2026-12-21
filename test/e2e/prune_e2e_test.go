//go:build e2e

package e2e_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInboxPruneRunsToSuccess(t *testing.T) {
	code, out := runBinary(t.Context(), "jobs", baseEnv(), []string{"inbox-prune"})

	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "job finished")
}

func TestJobsRefuseAnUnknownName(t *testing.T) {
	code, out := runBinary(t.Context(), "jobs", baseEnv(), []string{"no-such-job"})

	assert.Equal(t, 2, code, out)
	assert.Contains(t, out, "usage: jobs <name>")
}
