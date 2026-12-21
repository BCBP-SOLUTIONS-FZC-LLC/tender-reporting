package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecretFileReadsAndTrimsTheMountedValue(t *testing.T) {
	path := filepath.Join(t.TempDir(), "url")
	require.NoError(t, os.WriteFile(path, []byte("  postgres://x\n"), 0o600))

	got, err := SecretFile(path).Read()

	require.NoError(t, err)
	assert.Equal(t, "postgres://x", got)
	assert.True(t, SecretFile(path).Set())
}

func TestSecretFileRefusesUnsetMissingAndEmptyFiles(t *testing.T) {
	_, err := SecretFile("").Read()
	assert.ErrorIs(t, err, ErrSecretUnset)
	assert.False(t, SecretFile("").Set())

	_, err = SecretFile(filepath.Join(t.TempDir(), "absent")).Read()
	assert.ErrorContains(t, err, "read secret file")

	empty := filepath.Join(t.TempDir(), "empty")
	require.NoError(t, os.WriteFile(empty, []byte(" \n"), 0o600))
	_, err = SecretFile(empty).Read()
	assert.ErrorContains(t, err, "is empty")
}
