package analysis_test

import (
	"context"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_btree_pb "bonanza.build/pkg/proto/model/core/btree"
	model_core_spill_pb "bonanza.build/pkg/proto/model/core/spill"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

// flattenDirectory recursively converts a directory to a map whose keys
// are paths. Values are "directory", "file", or the target of the
// symbolic link prefixed with "-> ".
func flattenDirectory(
	t *testing.T,
	ctx context.Context,
	reader model_parser.MessageObjectReader[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]],
	directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree],
	prefix string,
	out map[string]string,
) {
	var errIter error
	directoryIndex := uint64(0)
	for node := range model_filesystem.DirectoryAllNodes(ctx, reader, directory, &errIter) {
		nodePath := prefix + node.Message.GetName()
		switch node.Message.WhichKind() {
		case model_filesystem_pb.DirectoryLeaf_Node_Directory_case:
			out[nodePath] = "directory"
			child, err := model_filesystem.DirectoryGetChild(ctx, reader, directory, directoryIndex)
			require.NoError(t, err)
			directoryIndex++
			flattenDirectory(t, ctx, reader, child, nodePath+"/", out)
		case model_filesystem_pb.DirectoryLeaf_Node_File_case:
			out[nodePath] = "file"
		case model_filesystem_pb.DirectoryLeaf_Node_Symlink_case:
			out[nodePath] = "-> " + node.Message.GetSymlink().GetTarget()
		default:
			t.Fatalf("unknown node type at %#v", nodePath)
		}
	}
	require.NoError(t, errIter)
}

func TestTargetActionInputRoot(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	directoryEntriesReader := model_parser.LookupParsedObjectReader(
		bct.parsedObjectPoolIngester,
		model_parser.NewProtoObjectParser[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]](),
	)
	key := newBuilderView[model_analysis_pb.TargetActionInputRoot_KeyView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetActionInputRoot_KeyBuilder {
		return (&model_analysis_pb.TargetActionInputRoot_KeyBuilder{}).
			SetId((&model_analysis_pb.TargetActionIdBuilder{}).
				SetLabel("@@main+//pkg:target").
				Build())
	})

	// newEnvironment creates an environment in which the action uses
	// source file @@tools+//:tool as a tool. For each of the lists
	// of source files provided, the action has a tool entry having
	// these files as its runfiles.
	newEnvironment := func(toolsRunfiles ...[]string) *MockTargetActionInputRootEnvironmentForTesting {
		e := NewMockTargetActionInputRootEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
				return model_core.CreatedObjectTree(createdObject), nil
			}).
			AnyTimes()
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).
			AnyTimes()
		e.EXPECT().ReferenceObject(gomock.Any()).
			DoAndReturn(func(entry model_core.MetadataEntry[model_core.CreatedObjectTree]) model_core.CreatedObjectTree {
				return entry.Metadata
			}).
			AnyTimes()
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetDirectoryCreationParametersObject(gomock.Any()).Return(bct.newDirectoryCreationParameters(), true)
		e.EXPECT().GetDirectoryAccessParametersObject(gomock.Any()).Return(&model_analysis.DirectoryReaders[model_core.CreatedObjectTree]{
			DirectoryEntries: directoryEntriesReader,
		}, true)
		e.EXPECT().GetFileCreationParametersValue(gomock.Any()).Return(newBuilderView[model_analysis_pb.FileCreationParameters_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.FileCreationParameters_ValueBuilder {
			return &model_analysis_pb.FileCreationParameters_ValueBuilder{}
		}))

		var tools []protorecord.Built[model_analysis_pb.TargetActionDefinition_FilesToRunProviderNodeView]
		for _, runfiles := range toolsRunfiles {
			var files []protorecord.Built[model_starlark_pb.ValueListView]
			for _, runfile := range runfiles {
				files = append(files, (&model_starlark_pb.ValueListBuilder{}).
					SetLeaf((&model_starlark_pb.ValueBuilder{}).
						SetFile((&model_starlark_pb.FileBuilder{}).SetLabel(runfile).Build()).
						Build()).
					Build())
			}
			tools = append(tools, (&model_core_btree_pb.NodeBuilder[model_analysis_pb.FilesToRunProviderView, wellknown.EmptyView]{}).
				SetLeaf((&model_analysis_pb.FilesToRunProviderBuilder{}).
					SetExecutable((&model_starlark_pb.FileBuilder{}).SetLabel("@@tools+//:tool").Build()).
					SetRunfilesFiles((&model_core_spill_pb.SpillableListBuilder[model_analysis_pb.FilesToRunProviderView, model_starlark_pb.ValueListView]{}).
						SetInline((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
							SetElements(protorecord.BuildRepeatedMessage(files...)).
							Build()).
						Build()).
					Build()).
				Build())
		}
		e.EXPECT().GetTargetActionValue(gomock.Any()).Return(newBuilderView[model_analysis_pb.TargetAction_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetAction_ValueBuilder {
			return (&model_analysis_pb.TargetAction_ValueBuilder{}).
				SetDefinition((&model_analysis_pb.TargetActionDefinitionBuilder{}).
					SetTools((&model_core_spill_pb.SpillableListBuilder[model_analysis_pb.TargetActionDefinitionView, model_analysis_pb.TargetActionDefinition_FilesToRunProviderNodeView]{}).
						SetInline((&list_pb.ListBuilder[model_analysis_pb.TargetActionDefinition_FilesToRunProviderNodeView]{}).
							SetElements(protorecord.BuildRepeatedMessage(tools...)).
							Build()).
						Build()).
					Build())
		}))
		return e
	}
	expectRootModule := func(e *MockTargetActionInputRootEnvironmentForTesting) {
		e.EXPECT().GetRootModuleValue(eqKey(&model_analysis_pb.RootModule_KeyBuilder{})).
			Return(newBuilderView[model_analysis_pb.RootModule_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RootModule_ValueBuilder {
				return (&model_analysis_pb.RootModule_ValueBuilder{}).SetRootModuleName("main")
			}))
	}
	expectSourceFile := func(e *MockTargetActionInputRootEnvironmentForTesting, sourcePath string, rootDirectory []*model_filesystem_pb.DirectoryEntryBuilder) {
		e.EXPECT().GetSourceTreeValue(eqKey((&model_analysis_pb.SourceTree_KeyBuilder{}).SetPath(sourcePath))).
			Return(newBuilderView[model_analysis_pb.SourceTree_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.SourceTree_ValueBuilder {
				return setTestMessages(&model_analysis_pb.SourceTree_ValueBuilder{}, rootDirectory, (*model_analysis_pb.SourceTree_ValueBuilder).SetRootDirectory)
			})).
			MinTimes(1)
	}
	newFile := func(name string) []*model_filesystem_pb.DirectoryEntryBuilder {
		return newTestDirectory(&testLeaves{
			Files: []*testFileNode{{
				Name:       name,
				Properties: &model_filesystem_pb.FilePropertiesBuilder{},
			}},
		})
	}
	compute := func(t *testing.T, e *MockTargetActionInputRootEnvironmentForTesting) map[string]string {
		value, err := bct.computer.ComputeTargetActionInputRootValue(ctx, key, e)
		require.NoError(t, err)
		inputRoot := model_core.Unpatch(e, model_core.BuildPatched(value)).Decay()
		rootDirectory, err := model_filesystem.DirectoryDereference(
			ctx,
			directoryEntriesReader,
			model_core.Nested(inputRoot, inputRoot.Message.GetInputRootReference()),
		)
		require.NoError(t, err)
		contents := map[string]string{}
		flattenDirectory(t, ctx, directoryEntriesReader, rootDirectory, "", contents)
		return contents
	}

	t.Run("MissingRootModule", func(t *testing.T) {
		e := newEnvironment()
		e.EXPECT().GetRootModuleValue(eqKey(&model_analysis_pb.RootModule_KeyBuilder{}))

		_, err := bct.computer.ComputeTargetActionInputRootValue(ctx, key, e)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("RunfilesInMainRepo", func(t *testing.T) {
		// Runfiles in the main repository should be accessible
		// both through the canonical name of the root module's
		// repo, and through "_main".
		e := newEnvironment([]string{"@@main+//pkg:data"})
		expectRootModule(e)
		expectSourceFile(e, "tools+/tool", singleChildDirectoryContents("tools+", newFile("tool")))
		expectSourceFile(e, "main+/pkg/data", singleChildDirectoryContents("main+", singleChildDirectoryContents("pkg", newFile("data"))))

		require.Equal(t, map[string]string{
			"bazel-out":                                    "directory",
			"bazel-out/none":                               "directory",
			"bazel-out/none/bin":                           "directory",
			"bazel-out/none/bin/external":                  "directory",
			"bazel-out/none/bin/external/main+":            "directory",
			"bazel-out/none/bin/external/main+/pkg":        "directory",
			"external":                                     "directory",
			"external/tools+":                              "directory",
			"external/tools+/tool":                         "file",
			"external/tools+/tool.runfiles":                "directory",
			"external/tools+/tool.runfiles/_main":          "-> main+",
			"external/tools+/tool.runfiles/main+":          "directory",
			"external/tools+/tool.runfiles/main+/pkg":      "directory",
			"external/tools+/tool.runfiles/main+/pkg/data": "file",
		}, compute(t, e))
	})

	t.Run("NoRunfilesInMainRepo", func(t *testing.T) {
		// A symbolic link would be dangling, meaning that
		// "_main/../other+/data" would not resolve. The name of
		// the root module should also not end up in the runfiles
		// directory, as that would prevent sharing of action
		// results between projects.
		e := newEnvironment([]string{"@@other+//:data"})
		expectRootModule(e)
		expectSourceFile(e, "tools+/tool", singleChildDirectoryContents("tools+", newFile("tool")))
		expectSourceFile(e, "other+/data", singleChildDirectoryContents("other+", newFile("data")))

		require.Equal(t, map[string]string{
			"bazel-out":                                 "directory",
			"bazel-out/none":                            "directory",
			"bazel-out/none/bin":                        "directory",
			"bazel-out/none/bin/external":               "directory",
			"bazel-out/none/bin/external/main+":         "directory",
			"bazel-out/none/bin/external/main+/pkg":     "directory",
			"external":                                  "directory",
			"external/tools+":                           "directory",
			"external/tools+/tool":                      "file",
			"external/tools+/tool.runfiles":             "directory",
			"external/tools+/tool.runfiles/_main":       "directory",
			"external/tools+/tool.runfiles/other+":      "directory",
			"external/tools+/tool.runfiles/other+/data": "file",
		}, compute(t, e))
	})

	t.Run("SameExecutable", func(t *testing.T) {
		// Tools having the same executable share a runfiles
		// directory. A symbolic link should be created if any of
		// them have runfiles in the main repository.
		e := newEnvironment(
			[]string{"@@other+//:data"},
			[]string{"@@main+//pkg:data"},
			[]string{"@@other+//:data"},
		)
		expectRootModule(e)
		expectSourceFile(e, "tools+/tool", singleChildDirectoryContents("tools+", newFile("tool")))
		expectSourceFile(e, "main+/pkg/data", singleChildDirectoryContents("main+", singleChildDirectoryContents("pkg", newFile("data"))))
		expectSourceFile(e, "other+/data", singleChildDirectoryContents("other+", newFile("data")))

		require.Equal(t, map[string]string{
			"bazel-out":                                    "directory",
			"bazel-out/none":                               "directory",
			"bazel-out/none/bin":                           "directory",
			"bazel-out/none/bin/external":                  "directory",
			"bazel-out/none/bin/external/main+":            "directory",
			"bazel-out/none/bin/external/main+/pkg":        "directory",
			"external":                                     "directory",
			"external/tools+":                              "directory",
			"external/tools+/tool":                         "file",
			"external/tools+/tool.runfiles":                "directory",
			"external/tools+/tool.runfiles/_main":          "-> main+",
			"external/tools+/tool.runfiles/main+":          "directory",
			"external/tools+/tool.runfiles/main+/pkg":      "directory",
			"external/tools+/tool.runfiles/main+/pkg/data": "file",
			"external/tools+/tool.runfiles/other+":         "directory",
			"external/tools+/tool.runfiles/other+/data":    "file",
		}, compute(t, e))
	})
}
