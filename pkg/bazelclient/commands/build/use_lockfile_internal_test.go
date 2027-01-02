package build

import (
	"testing"

	"bonanza.build/pkg/bazelclient/arguments"
	"bonanza.build/pkg/encoding/protorecord"

	"github.com/stretchr/testify/require"
)

func TestGetUseLockfile(t *testing.T) {
	t.Run("Off", func(t *testing.T) {
		require.False(t, getUseLockfile(arguments.LockfileMode_Off).IsSet())
	})

	t.Run("Update", func(t *testing.T) {
		useLockfile := getUseLockfile(arguments.LockfileMode_Update)
		require.True(t, useLockfile.IsSet())
		view := protorecord.ToView(useLockfile)
		require.False(t, view.GetError())
		require.False(t, view.GetMaximumCacheDuration().IsSet())
	})

	t.Run("Refresh", func(t *testing.T) {
		// Mutable information should be refreshed every hour,
		// just like in Bazel.
		view := protorecord.ToView(getUseLockfile(arguments.LockfileMode_Refresh))
		require.False(t, view.GetError())
		require.Equal(t, int64(3600), view.GetMaximumCacheDuration().GetSeconds())
	})

	t.Run("Error", func(t *testing.T) {
		view := protorecord.ToView(getUseLockfile(arguments.LockfileMode_Error))
		require.True(t, view.GetError())
		require.False(t, view.GetMaximumCacheDuration().IsSet())
	})
}
