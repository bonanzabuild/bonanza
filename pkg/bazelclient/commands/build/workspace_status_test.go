package build

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFormatWorkspaceStatus(t *testing.T) {
	now := time.Date(2023, 6, 2, 1, 44, 29, 0, time.UTC)

	t.Run("Defaults", func(t *testing.T) {
		stable, volatile, err := formatWorkspaceStatus("", "", now, "host", "user")
		require.NoError(t, err)
		require.Equal(t, "BUILD_EMBED_LABEL \nBUILD_HOST host\nBUILD_USER user\n", stable)
		require.Equal(t, "BUILD_TIMESTAMP 1685670269\nFORMATTED_DATE 2023 Jun 02 01 44 29 Fri\n", volatile)
	})

	t.Run("CommandOutput", func(t *testing.T) {
		stable, volatile, err := formatWorkspaceStatus(
			"CURRENT_TIME 12345\nSTABLE_SCM_REVISION abc123\n",
			"release-1",
			now, "host", "user",
		)
		require.NoError(t, err)
		require.Equal(t, "BUILD_EMBED_LABEL release-1\nBUILD_HOST host\nBUILD_USER user\nSTABLE_SCM_REVISION abc123\n", stable)
		require.Equal(t, "BUILD_TIMESTAMP 1685670269\nCURRENT_TIME 12345\nFORMATTED_DATE 2023 Jun 02 01 44 29 Fri\n", volatile)
	})

	t.Run("SpecialKeyOverridesDefault", func(t *testing.T) {
		stable, _, err := formatWorkspaceStatus("BUILD_EMBED_LABEL custom\n", "flag", now, "host", "user")
		require.NoError(t, err)
		require.Equal(t, "BUILD_EMBED_LABEL custom\nBUILD_HOST host\nBUILD_USER user\n", stable)
	})

	t.Run("ValueWithSpaces", func(t *testing.T) {
		_, volatile, err := formatWorkspaceStatus("VALUE  leading and trailing  \r\nEMPTY\n", "", now, "host", "user")
		require.NoError(t, err)
		require.Equal(t, "BUILD_TIMESTAMP 1685670269\nEMPTY \nFORMATTED_DATE 2023 Jun 02 01 44 29 Fri\nVALUE  leading and trailing  \n", volatile)
	})

	t.Run("DuplicateKey", func(t *testing.T) {
		_, _, err := formatWorkspaceStatus("KEY one\nKEY two\n", "", now, "host", "user")
		require.EqualError(t, err, "duplicate workspace status key \"KEY\"")
	})

	t.Run("InvalidKey", func(t *testing.T) {
		_, _, err := formatWorkspaceStatus("lowercase value\n", "", now, "host", "user")
		require.EqualError(t, err, "invalid workspace status key \"lowercase\"")
	})

	t.Run("InvalidEmbedLabel", func(t *testing.T) {
		_, _, err := formatWorkspaceStatus("", "line1\nline2", now, "host", "user")
		require.EqualError(t, err, "--embed_label must not contain control characters")
	})
}

func TestRunWorkspaceStatusCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a POSIX shell")
	}
	workspaceDirectory := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(workspaceDirectory, "marker"), []byte("content\n"), 0o600))

	output, err := runWorkspaceStatusCommand(context.Background(), workspaceDirectory, "cat marker && echo 'STABLE_FOO bar'")
	require.NoError(t, err)
	require.Equal(t, "content\nSTABLE_FOO bar\n", output)

	_, err = runWorkspaceStatusCommand(context.Background(), workspaceDirectory, "echo error >&2 && exit 1")
	require.ErrorContains(t, err, "error")
}
