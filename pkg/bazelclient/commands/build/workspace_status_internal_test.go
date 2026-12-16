package build

import (
	"testing"
	"time"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

func TestNewWorkspaceStatus(t *testing.T) {
	t.Run("Default", func(t *testing.T) {
		// Without any options, the status should not depend on
		// the system or the current time.
		require.Equal(t, WorkspaceStatus{
			stable: map[string]string{
				"BUILD_EMBED_LABEL": "",
				"BUILD_HOST":        "redacted",
				"BUILD_USER":        "redacted",
			},
			volatile: map[string]string{
				"BUILD_TIMESTAMP": "0",
				"FORMATTED_DATE":  "1970 Jan 01 00 00 00 Thu",
			},
		}, DefaultWorkspaceStatus)
	})

	timestamp := time.Unix(1685670269, 0)

	t.Run("Command", func(t *testing.T) {
		// Keys that are always present may be overridden.
		// Values may be absent, or contain spaces. The date
		// should be derived from the overridden timestamp.
		status, err := newWorkspaceStatus(
			"STABLE_SCM_REVISION abc123\r\n\nEMPTY\nMESSAGE Hello  world \nBUILD_HOST other\nBUILD_TIMESTAMP 1\n",
			"v1.0",
			timestamp,
		)
		require.NoError(t, err)
		require.Equal(t, WorkspaceStatus{
			stable: map[string]string{
				"BUILD_EMBED_LABEL":   "v1.0",
				"BUILD_HOST":          "other",
				"BUILD_USER":          "redacted",
				"STABLE_SCM_REVISION": "abc123",
			},
			volatile: map[string]string{
				"BUILD_TIMESTAMP": "1",
				"EMPTY":           "",
				"FORMATTED_DATE":  "1970 Jan 01 00 00 01 Thu",
				"MESSAGE":         "Hello  world",
			},
		}, status)
	})

	t.Run("FormattedDate", func(t *testing.T) {
		// An explicitly provided date should be left as is.
		status, err := newWorkspaceStatus("FORMATTED_DATE today\n", "", timestamp)
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			"BUILD_TIMESTAMP": "1685670269",
			"FORMATTED_DATE":  "today",
		}, status.volatile)
	})

	t.Run("InvalidTimestamp", func(t *testing.T) {
		_, err := newWorkspaceStatus("BUILD_TIMESTAMP today\n", "", timestamp)
		require.ErrorContains(t, err, "invalid BUILD_TIMESTAMP \"today\"")
	})
}

func TestGetWorkspaceStatus(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1685670269")
	workspacePath := path.LocalFormat.NewParser(t.TempDir())

	status, err := getWorkspaceStatus(t.Context(), workspacePath, "echo STABLE_FOO bar", "")
	require.NoError(t, err)
	require.Equal(t, "bar", status.stable["STABLE_FOO"])
	require.Equal(t, "1685670269", status.volatile["BUILD_TIMESTAMP"])

	_, err = getWorkspaceStatus(t.Context(), workspacePath, "exit 3", "")
	require.EqualError(t, err, "failed to run --workspace_status_command=\"exit 3\": exit status 3")

	_, err = getWorkspaceStatus(t.Context(), workspacePath, "", "a\nb")
	require.EqualError(t, err, "--embed_label must not contain multiple lines")
}

func TestFormatWorkspaceStatusFile(t *testing.T) {
	require.Equal(
		t,
		"BUILD_USER user\nEMPTY \nMESSAGE Hello  world\n",
		string(formatWorkspaceStatusFile(map[string]string{
			"MESSAGE":    "Hello  world",
			"EMPTY":      "",
			"BUILD_USER": "user",
		})),
	)
}
