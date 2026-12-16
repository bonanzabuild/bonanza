package build

import (
	"testing"

	"github.com/buildbarn/bb-storage/pkg/filesystem"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

func TestInMemoryCapturableDirectory(t *testing.T) {
	a, b, c := path.MustNewComponent("a"), path.MustNewComponent("b"), path.MustNewComponent("c")
	root := &inMemoryCapturableDirectory{
		files: map[path.Component][]byte{c: []byte("Hello"), a: nil},
	}

	// Merkle tree creation requires that entries are sorted.
	entries, err := root.ReadDir()
	require.NoError(t, err)
	require.Equal(t, []filesystem.FileInfo{
		filesystem.NewFileInfo(a, filesystem.FileTypeRegularFile, false),
		filesystem.NewFileInfo(c, filesystem.FileTypeRegularFile, false),
	}, entries)

	_, _, err = root.EnterCapturableDirectory(a)
	require.Error(t, err)
	_, err = root.OpenForFileMerkleTreeCreation(b)
	require.Error(t, err)
	f, err := root.OpenForFileMerkleTreeCreation(c)
	require.NoError(t, err)
	f.Discard()
}
