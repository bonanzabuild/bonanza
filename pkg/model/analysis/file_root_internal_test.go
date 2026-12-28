package analysis

import (
	"maps"
	"slices"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

func TestFileAndDependenciesCopierDanglingSymlinks(t *testing.T) {
	// newExternalDirectory creates a directory containing two repos.
	// Repo "x" contains symbolic links pointing into repo "y", of
	// which one points to a file that exists, and others that are
	// dangling.
	file := &changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{}
	newExternalDirectory := func() *testChangeTrackingDirectory {
		return &testChangeTrackingDirectory{
			directories: map[path.Component]*testChangeTrackingDirectory{
				path.MustNewComponent("x"): {
					symlinks: map[path.Component]path.Parser{
						path.MustNewComponent("exists"):          path.UNIXFormat.NewParser("../y/file"),
						path.MustNewComponent("missing"):         path.UNIXFormat.NewParser("../y/missing"),
						path.MustNewComponent("not_a_directory"): path.UNIXFormat.NewParser("../y/file/child"),
						path.MustNewComponent("above_root"):      path.UNIXFormat.NewParser("../../escape"),
					},
				},
				path.MustNewComponent("y"): {
					files: map[path.Component]*changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
						path.MustNewComponent("file"):  file,
						path.MustNewComponent("other"): file,
					},
				},
			},
		}
	}
	copyRepo := func(allowDanglingSymlinks bool) (*testChangeTrackingDirectory, error) {
		loadOptions := &changeTrackingDirectoryLoadOptions[model_core.CreatedObjectTree]{
			context: t.Context(),
		}
		copier := newFileAndDependenciesCopier[model_core.CreatedObjectTree, model_core.CreatedObjectTree](loadOptions)
		copier.allowDanglingSymlinks = allowDanglingSymlinks
		var rootDirectory testChangeTrackingDirectory
		err := copier.copyFileAndDependencies(
			copier.newResolver(newExternalDirectory(), &rootDirectory),
			path.UNIXFormat.NewParser("x"),
			/* fileType = */ nil,
		)
		return &rootDirectory, err
	}

	t.Run("Disallowed", func(t *testing.T) {
		// By default, dangling symbolic links cause copying to
		// fail.
		_, err := copyRepo(false)
		require.Error(t, err)
	})

	t.Run("Allowed", func(t *testing.T) {
		// If permitted, dangling symbolic links should be left
		// as is. Only the files that symbolic links point to
		// should be copied.
		rootDirectory, err := copyRepo(true)
		require.NoError(t, err)

		require.ElementsMatch(t, []path.Component{
			path.MustNewComponent("x"),
			path.MustNewComponent("y"),
		}, slices.Collect(maps.Keys(rootDirectory.directories)))
		require.ElementsMatch(t, []path.Component{
			path.MustNewComponent("above_root"),
			path.MustNewComponent("exists"),
			path.MustNewComponent("missing"),
			path.MustNewComponent("not_a_directory"),
		}, slices.Collect(maps.Keys(rootDirectory.directories[path.MustNewComponent("x")].symlinks)))
		require.Equal(t, map[path.Component]*changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
			path.MustNewComponent("file"): file,
		}, rootDirectory.directories[path.MustNewComponent("y")].files)
	})
}

func TestFileAndDependenciesCopierSymlinkToSymlinkInSibling(t *testing.T) {
	// Copying directory "x" should also copy the file in "y" to which
	// the symbolic links in its subdirectories point. Those may be
	// symbolic links in siblings whose contents have not been loaded
	// yet. As siblings are visited in random order, let "a" and "b"
	// point to each other, so that this always occurs.
	contents := newTestMessage(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) []*model_filesystem_pb.DirectoryEntryBuilder {
		newSymlinkEntry := func(name, target string) protorecord.Built[model_filesystem_pb.DirectoryEntryView] {
			return (&model_filesystem_pb.DirectoryEntryBuilder{}).
				SetLeaf((&model_filesystem_pb.DirectoryLeafBuilder{}).
					SetNode((&model_filesystem_pb.DirectoryLeaf_NodeBuilder{}).
						SetName(name).
						SetSymlink((&model_filesystem_pb.SymlinkPropertiesBuilder{}).SetTarget(target).Build()).Build()).Build()).Build()
		}
		return []*model_filesystem_pb.DirectoryEntryBuilder{
			testDirectoryContentsEntry(
				newSymlinkEntry("alias", "../../y/file"),
				newSymlinkEntry("link", "../b/alias"),
			),
			testDirectoryContentsEntry(
				newSymlinkEntry("alias", "../../y/file"),
				newSymlinkEntry("link", "../a/alias"),
			),
			testDirectoryNodeEntry("a", 0),
			testDirectoryNodeEntry("b", 0),
		}
	})
	file := &changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{}
	sourceRootDirectory := testChangeTrackingDirectory{
		directories: map[path.Component]*testChangeTrackingDirectory{
			path.MustNewComponent("x"): {
				unmodifiedDirectory: newUnmodifiedDirectoryFromContents(
					model_core.Nested(contents, model_core.MustBuildRepeatedMessage[model_filesystem_pb.DirectoryEntryView](contents.Message...)),
				),
			},
			path.MustNewComponent("y"): {
				files: map[path.Component]*changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
					path.MustNewComponent("file"): file,
				},
			},
		},
	}
	copier := newFileAndDependenciesCopier[model_core.CreatedObjectTree, model_core.CreatedObjectTree](
		&changeTrackingDirectoryLoadOptions[model_core.CreatedObjectTree]{
			context: t.Context(),
		},
	)
	var rootDirectory testChangeTrackingDirectory
	require.NoError(t, copier.copyFileAndDependencies(
		copier.newResolver(&sourceRootDirectory, &rootDirectory),
		path.UNIXFormat.NewParser("x"),
		/* fileType = */ nil,
	))

	require.Equal(t, map[path.Component]*changeTrackingFile[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
		path.MustNewComponent("file"): file,
	}, rootDirectory.directories[path.MustNewComponent("y")].files)
}
