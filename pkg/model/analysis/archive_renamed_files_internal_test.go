package analysis

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeArchiveEntryName(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		for name, expected := range map[string]string{
			"a/b":       "a/b",
			"./a/b":     "a/b",
			"a//b":      "a/b",
			"a/./b/":    "a/b",
			"./":        ".",
			"":          ".",
			"a/b/c.txt": "a/b/c.txt",
		} {
			normalized, err := normalizeArchiveEntryName(name)
			require.NoError(t, err, name)
			require.Equal(t, expected, normalized, name)
		}
	})

	t.Run("Invalid", func(t *testing.T) {
		for _, name := range []string{
			"/a/b",
			"../a",
			"a/../b",
		} {
			_, err := normalizeArchiveEntryName(name)
			require.Error(t, err, name)
		}
	})
}

func TestNewArchiveRenamedFiles(t *testing.T) {
	t.Run("Valid", func(t *testing.T) {
		_, err := newArchiveRenamedFiles(map[string]string{
			"./a/File.txt": "a/upper.txt",
			"b/File.txt":   "b/upper.txt",
		})
		require.NoError(t, err)
	})

	t.Run("AbsoluteKey", func(t *testing.T) {
		_, err := newArchiveRenamedFiles(map[string]string{
			"/bin/nvcc.profile": "bin/nvcc.profile.orig",
		})
		require.ErrorContains(t, err, "invalid rename_files key \"/bin/nvcc.profile\"")
	})

	t.Run("KeyLeavingArchive", func(t *testing.T) {
		_, err := newArchiveRenamedFiles(map[string]string{
			"a/../b": "c",
		})
		require.ErrorContains(t, err, "invalid rename_files key \"a/../b\"")
	})

	t.Run("EmptyKey", func(t *testing.T) {
		_, err := newArchiveRenamedFiles(map[string]string{
			"./": "a",
		})
		require.EqualError(t, err, "rename_files key \"./\" does not refer to an archive entry")
	})

	t.Run("DuplicateKeys", func(t *testing.T) {
		_, err := newArchiveRenamedFiles(map[string]string{
			"./a/b": "c",
			"a/b":   "d",
		})
		require.EqualError(t, err, "rename_files keys \"./a/b\" and \"a/b\" refer to the same archive entry")
	})
}
