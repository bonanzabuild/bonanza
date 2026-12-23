package analysis

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

// relativizeSymlinksTestEnvironment provides the source trees that
// relativizeSymlinks() requests. Requesting any other value panics, as
// the embedded interface is nil.
type relativizeSymlinksTestEnvironment struct {
	moduleOrRepositoryContextEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]

	sourceTree     model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree]
	requestedPaths []string
}

func (e *relativizeSymlinksTestEnvironment) GetSourceTreeValue(key *model_analysis_pb.SourceTree_KeyBuilder) model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree] {
	e.requestedPaths = append(e.requestedPaths, builderToView[model_analysis_pb.SourceTree_KeyView](key).GetPath())
	return e.sourceTree
}

func TestModuleOrRepositoryContextRelativizeSymlinks(t *testing.T) {
	t.Run("RepoPlatformPathWithDotDotAfterDirectory", func(t *testing.T) {
		// Targets of symbolic links that refer to paths on the
		// repo platform may contain ".." components. These must
		// be preserved, also if the preceding component is a
		// directory instead of a symbolic link.
		var stableInputRootPath model_starlark.PathResolver
		require.NoError(t, path.Resolve(path.UNIXFormat.NewParser("/stable/root"), &stableInputRootPath))
		virtualRootScopeWalkerFactory, err := path.NewVirtualRootScopeWalkerFactory(stableInputRootPath.CurrentPath, nil)
		require.NoError(t, err)

		// Source tree of a repo platform on which /usr/lib is a
		// directory.
		sourceTree := newTestMessage(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.SourceTree_ValueBuilder {
			return (&model_analysis_pb.SourceTree_ValueBuilder{}).SetRootDirectory(protorecord.BuildRepeatedMessage(
				testDirectoryContentsEntry(
					testDirectoryContentsEntry(
						testDirectoryContentsEntry(
							(&model_filesystem_pb.DirectoryEntryBuilder{}).
								SetLeaf((&model_filesystem_pb.DirectoryLeafBuilder{}).
									SetNode((&model_filesystem_pb.DirectoryLeaf_NodeBuilder{}).
										SetName("java").
										SetFile(newTestFileProperties(patcher, "Hello", true).Build()).Build()).Build()).Build(),
						).Build(),
						testDirectoryContentsEntry().Build(),
						testDirectoryNodeEntry("bin", 0).Build(),
						testDirectoryNodeEntry("lib", 0).Build(),
					).Build(),
					testDirectoryNodeEntry("usr", 2).Build(),
				).Build(),
				testDirectoryNodeEntry(copiedFromRepoPlatformName, 1).Build(),
			))
		})

		repoComponent := newTestComponent("foo+")
		javaComponent := newTestComponent("java")
		repoDirectory := &testChangeTrackingDirectory{}
		require.NoError(t, repoDirectory.setSymlink(nil, javaComponent, path.UNIXFormat.NewParser("/usr/lib/../bin/java")))
		externalDirectory := &testChangeTrackingDirectory{}
		externalDirectory.setDirectorySimple(repoComponent, repoDirectory)
		inputRootDirectory := &testChangeTrackingDirectory{}
		inputRootDirectory.setDirectorySimple(model_starlark.ComponentExternal, externalDirectory)

		e := &relativizeSymlinksTestEnvironment{
			sourceTree: testMessageBuilderView[model_analysis_pb.SourceTree_ValueView](sourceTree),
		}
		mrc := &moduleOrRepositoryContext[model_core.CreatedObjectTree, model_core.CreatedObjectTree]{
			context:                t.Context(),
			environment:            e,
			subdirectoryComponents: []path.Component{model_starlark.ComponentExternal, repoComponent},

			directoryCreationParameters: &model_filesystem.DirectoryCreationParameters{},
			directoryLoadOptions: &changeTrackingDirectoryLoadOptions[model_core.CreatedObjectTree]{
				context: t.Context(),
			},
			directoryReaders:              &DirectoryReaders[model_core.CreatedObjectTree]{},
			virtualRootScopeWalkerFactory: virtualRootScopeWalkerFactory,

			inputRootDirectory:    inputRootDirectory,
			loadedSourceTreePaths: map[string]struct{}{},
		}
		require.NoError(t, mrc.relativizeSymlinks(1))

		require.Equal(t, []string{"copied_from_repo_platform/usr/lib/../bin/java"}, e.requestedPaths)
		target, scopeWalker := path.EmptyBuilder.Join(path.VoidScopeWalker)
		require.NoError(t, path.Resolve(repoDirectory.symlinks[javaComponent], scopeWalker))
		require.Equal(t, "../copied_from_repo_platform/usr/lib/../bin/java", target.GetUNIXString())
	})
}
