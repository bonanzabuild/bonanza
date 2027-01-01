package analysis_test

import (
	"context"
	"strings"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestToolRoot(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)
	directoryEntriesReader := model_parser.LookupParsedObjectReader(
		bct.parsedObjectPoolIngester,
		model_parser.NewProtoObjectParser[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]](),
	)

	// runfiles of the tool, using the same fields as
	// FilesToRunProvider.
	type runfiles struct {
		files        []protorecord.Built[model_starlark_pb.ValueListView]
		symlinks     []protorecord.Built[model_starlark_pb.ValueListView]
		rootSymlinks []protorecord.Built[model_starlark_pb.ValueListView]
	}
	newToolID := func() protorecord.Built[model_analysis_pb.TargetIdView] {
		return (&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@tool+//:tool").Build()
	}

	// compute the root of tool "@@tool+//:tool", having the provided
	// runfiles.
	computeWithExecutable := func(t *testing.T, executable protorecord.Built[model_starlark_pb.FileView], missingSourceTrees []string, setRunfiles func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *runfiles)) (map[string]string, error) {
		e := NewMockToolRootEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).AnyTimes()
		e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
				return model_core.CreatedObjectTree(createdObject), nil
			}).AnyTimes()
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetDirectoryCreationParametersObject(gomock.Any()).Return(bct.newDirectoryCreationParameters(), true)
		e.EXPECT().GetDirectoryAccessParametersObject(gomock.Any()).Return(&model_analysis.DirectoryReaders[model_core.CreatedObjectTree]{
			DirectoryEntries: directoryEntriesReader,
		}, true)

		// All source trees contain a single file, except for
		// "data+/dir", which is a directory.
		e.EXPECT().GetSourceTreeValue(gomock.Any()).
			DoAndReturn(func(key *model_analysis_pb.SourceTree_KeyBuilder) model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree] {
				for _, missingSourceTree := range missingSourceTrees {
					if key.GetPath() == missingSourceTree {
						return model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree]{}
					}
				}
				components := strings.Split(key.GetPath(), "/")
				if key.GetPath() == "data+/dir" {
					components = append(components, "nested")
				}
				contents := newTestDirectory(&testLeaves{
					Files: []*testFileNode{{
						Name:       components[len(components)-1],
						Properties: &model_filesystem_pb.FilePropertiesBuilder{},
					}},
				})
				for i := len(components) - 2; i >= 0; i-- {
					contents = singleChildDirectoryContents(components[i], contents)
				}
				return newBuilderView[model_analysis_pb.SourceTree_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.SourceTree_ValueBuilder {
					return setTestMessages(&model_analysis_pb.SourceTree_ValueBuilder{}, contents, (*model_analysis_pb.SourceTree_ValueBuilder).SetRootDirectory)
				})
			}).AnyTimes()

		e.EXPECT().GetTargetFilesToRunValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_KeyBuilder {
				return (&model_analysis_pb.TargetFilesToRun_KeyBuilder{}).SetTarget(newToolID())
			}),
		).Return(newBuilderView[model_analysis_pb.TargetFilesToRun_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			var r runfiles
			setRunfiles(patcher, &r)
			return (&model_analysis_pb.TargetFilesToRun_ValueBuilder{}).
				SetExecutable(executable).
				SetRunfilesFiles(newTestSpillableRunfiles(r.files...)).
				SetRunfilesSymlinks(newTestSpillableRunfiles(r.symlinks...)).
				SetRunfilesRootSymlinks(newTestSpillableRunfiles(r.rootSymlinks...))
		}))

		key := newBuilderView[model_analysis_pb.ToolRoot_KeyView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ToolRoot_KeyBuilder {
			return (&model_analysis_pb.ToolRoot_KeyBuilder{}).SetTarget(newToolID())
		})
		value, err := bct.computer.ComputeToolRootValue(ctx, key, e)
		if err != nil {
			return nil, err
		}

		// Flatten the runfiles directory into a map. Symlinks are
		// denoted by their target, while empty directories have a
		// trailing slash.
		_, metadata := value.Patcher.SortAndSetReferences()
		toolRoot := testMessageBuilderView[model_analysis_pb.ToolRoot_ValueView](
			model_core.NewMessage(value.Message, object.OutgoingReferencesList[model_core.CreatedObjectTree](metadata)),
		)
		const runfilesPrefix = "external/tool+/tool.runfiles/"
		flattened := map[string]string{}
		var flatten func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree])
		flatten = func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree]) {
			if runfilesPath, ok := strings.CutPrefix(prefix, runfilesPrefix); ok && directory.Message.IsEmpty() {
				flattened[runfilesPath] = ""
			}
			var errIter error
			childIndex := uint64(0)
			for node := range model_filesystem.DirectoryAllNodes(ctx, directoryEntriesReader, directory, &errIter) {
				nodePath := prefix + node.Message.GetName()
				if node.Message.WhichKind() == model_filesystem_pb.DirectoryLeaf_Node_Directory_case {
					child, err := model_filesystem.DirectoryGetChild(ctx, directoryEntriesReader, directory, childIndex)
					require.NoError(t, err)
					childIndex++
					flatten(nodePath+"/", child)
				} else if runfilesPath, ok := strings.CutPrefix(nodePath, runfilesPrefix); ok {
					flattened[runfilesPath] = node.Message.GetSymlink().GetTarget()
				}
			}
			require.NoError(t, errIter)
		}
		flatten("", model_core.Nested(toolRoot, toolRoot.Message.GetRootDirectory()))
		return flattened, nil
	}
	compute := func(t *testing.T, setRunfiles func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *runfiles)) (map[string]string, error) {
		return computeWithExecutable(t, (&model_starlark_pb.FileBuilder{}).SetLabel("@@tool+//:tool").Build(), nil, setRunfiles)
	}

	t.Run("NoRunfiles", func(t *testing.T) {
		// The runfiles directory should be created, even if the
		// target does not provide any runfiles. Tests need to be
		// launched from within this directory.
		runfiles, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *runfiles) {
		})
		require.NoError(t, err)
		require.Equal(t, map[string]string{"_main/": ""}, runfiles)
	})
}
