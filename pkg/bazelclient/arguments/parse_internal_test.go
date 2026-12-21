package arguments

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExpandWorkspaceInPathFlag(t *testing.T) {
	workspacePath := "/home/bob/myproject"
	expand := func(value string, workspacePath *string) string {
		expandWorkspaceInPathFlag(&value, workspacePath)
		return value
	}

	t.Run("InsideWorkspace", func(t *testing.T) {
		require.Equal(t, "/home/bob/myproject/keys", expand("%workspace%/keys", &workspacePath))
		require.Equal(t, "/home/bob/myproject", expand("%workspace%", &workspacePath))
		require.Equal(t, "relative/keys", expand("relative/keys", &workspacePath))
		require.Equal(t, "/etc/keys", expand("/etc/keys", &workspacePath))
		require.Equal(t, "", expand("", &workspacePath))
	})

	t.Run("OutsideWorkspace", func(t *testing.T) {
		// Paths relative to the workspace should be cleared,
		// so that defaults don't cause commands that can run
		// outside of a workspace to fail.
		require.Equal(t, "", expand("%workspace%/keys", nil))
		require.Equal(t, "relative/keys", expand("relative/keys", nil))
	})
}

func TestExpandWorkspaceInKeyedPathListFlag(t *testing.T) {
	workspacePath := "/home/bob/myproject"
	expand := func(workspacePath *string, values ...string) []string {
		expandWorkspaceInKeyedPathListFlag(&values, workspacePath)
		return values
	}

	t.Run("InsideWorkspace", func(t *testing.T) {
		require.Equal(
			t,
			[]string{"foo=/home/bob/myproject/foo", "bar=relative/bar", "baz=", "qux"},
			expand(&workspacePath, "foo=%workspace%/foo", "bar=relative/bar", "baz=", "qux"),
		)
	})

	t.Run("OutsideWorkspace", func(t *testing.T) {
		// Values containing paths relative to the workspace
		// should be removed.
		require.Equal(
			t,
			[]string{"bar=relative/bar"},
			expand(nil, "foo=%workspace%/foo", "bar=relative/bar"),
		)
	})
}
