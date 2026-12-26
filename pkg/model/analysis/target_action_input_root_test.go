package analysis_test

import (
	"context"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_filesystem "bonanza.build/pkg/model/filesystem"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_spill_pb "bonanza.build/pkg/proto/model/core/spill"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/go-cdc"
	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestTargetActionInputRoot(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)
	directoryEntriesReader := model_parser.LookupParsedObjectReader(
		bct.parsedObjectPoolIngester,
		model_parser.NewProtoObjectParser[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]](),
	)

	newTool := func(name string) protorecord.Built[model_analysis_pb.TargetIdView] {
		return (&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@tools+//:" + name).Build()
	}
	newFile := func(name string) *testLeaves {
		return &testLeaves{
			Files: []*testFileNode{{
				Name:       name,
				Properties: &model_filesystem_pb.FilePropertiesBuilder{},
			}},
		}
	}

	id := (&model_analysis_pb.TargetActionIdBuilder{}).
		SetTarget((&model_analysis_pb.TargetIdBuilder{}).
			SetLabel("@@main+//:target").Build()).
		SetActionId([]byte{1}).Build()

	// compute the input root of an action that has a single input
	// file, uses tools "tool1" and "tool2", and whose command refers
	// to a param file. All tools should be requested, even if the
	// command, the input file or other tools are missing.
	compute := func(t *testing.T, commandMissing, sourceTreeMissing bool, missingTools map[string]bool) ([]string, error) {
		e := NewMockTargetActionInputRootEnvironmentForTesting(ctrl)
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
		e.EXPECT().GetTargetActionValue(gomock.Any()).
			Return(testMessageBuilderView[model_analysis_pb.TargetAction_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
				(&model_analysis_pb.TargetAction_ValueBuilder{}).
					SetDefinition((&model_analysis_pb.TargetActionDefinitionBuilder{}).
						SetInputs((&model_core_spill_pb.SpillableListBuilder[model_analysis_pb.TargetActionDefinitionView, model_starlark_pb.ValueListView]{}).
							SetInline((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
								SetElements(protorecord.BuildRepeatedMessage(
									(&model_starlark_pb.ValueListBuilder{}).
										SetLeaf((&model_starlark_pb.ValueBuilder{}).
											SetFile((&model_starlark_pb.FileBuilder{}).SetLabel("@@main+//:input").Build()).Build()).Build(),
								)).Build()).Build()).
						SetTools(protorecord.BuildRepeatedMessage(newTool("tool1"), newTool("tool2"))).Build()),
			)))

		var command model_core.Message[model_analysis_pb.TargetActionCommand_ValueView, model_core.CreatedObjectTree]
		if !commandMissing {
			paramFileContents, err := model_filesystem.CreateFileMerkleTree(
				ctx,
				bct.newFileCreationParameters(),
				cdc.NewBytesPeeker([]byte("--foo")),
				model_filesystem.NewSimpleFileMerkleTreeCapturer[model_core.CreatedObjectTree](createdObjectTreeCapturer{}),
			)
			require.NoError(t, err)
			command = newBuilderView[model_analysis_pb.TargetActionCommand_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetActionCommand_ValueBuilder {
				return (&model_analysis_pb.TargetActionCommand_ValueBuilder{}).
					SetParamFiles(protorecord.BuildRepeatedMessage(
						(&model_analysis_pb.TargetActionCommand_Value_ParamFileBuilder{}).
							SetName("params-0").
							SetProperties((&model_filesystem_pb.FilePropertiesBuilder{}).
								SetContents(paramFileContents.Merge(patcher)).Build()).Build(),
					))
			})
		}
		e.EXPECT().GetTargetActionCommandValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetActionCommand_KeyBuilder {
				return (&model_analysis_pb.TargetActionCommand_KeyBuilder{}).SetId(id)
			}),
		).Return(command)

		var sourceTree model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree]
		if !sourceTreeMissing {
			sourceTree = newBuilderView[model_analysis_pb.SourceTree_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.SourceTree_ValueBuilder {
				return setTestMessages(
					&model_analysis_pb.SourceTree_ValueBuilder{},
					singleChildDirectoryContents("main+", newTestDirectory(newFile("input"))),
					(*model_analysis_pb.SourceTree_ValueBuilder).SetRootDirectory,
				)
			})
		}
		e.EXPECT().GetSourceTreeValue(gomock.Any()).Return(sourceTree)
		for _, name := range []string{"tool1", "tool2"} {
			var toolRoot model_core.Message[model_analysis_pb.ToolRoot_ValueView, model_core.CreatedObjectTree]
			if !missingTools[name] {
				toolRoot = newBuilderView[model_analysis_pb.ToolRoot_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ToolRoot_ValueBuilder {
					return setTestMessages(
						&model_analysis_pb.ToolRoot_ValueBuilder{},
						singleChildDirectoryContents(
							"external",
							singleChildDirectoryContents(
								"tools+",
								withDirectories(
									newTestDirectory(newFile(name)),
									directoryNode(name+".runfiles", newTestDirectory(newFile("runfile"))),
								),
							),
						),
						(*model_analysis_pb.ToolRoot_ValueBuilder).SetRootDirectory,
					)
				})
			}
			e.EXPECT().GetToolRootValue(
				eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ToolRoot_KeyBuilder {
					return (&model_analysis_pb.ToolRoot_KeyBuilder{}).SetTarget(newTool(name))
				}),
			).Return(toolRoot)
		}

		value, err := bct.computer.ComputeTargetActionInputRootValue(
			ctx,
			testMessageBuilderView[model_analysis_pb.TargetActionInputRoot_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
				(&model_analysis_pb.TargetActionInputRoot_KeyBuilder{}).SetId(id),
			)),
			e,
		)
		if err != nil {
			return nil, err
		}

		// Obtain the paths of all files and directories, and the
		// contents of files that are not empty.
		_, metadata := value.Patcher.SortAndSetReferences()
		inputRoot := testMessageBuilderView[model_analysis_pb.TargetActionInputRoot_ValueView](
			model_core.NewMessage(value.Message, object.OutgoingReferencesList[model_core.CreatedObjectTree](metadata)),
		)
		rootDirectory, err := model_filesystem.DirectoryDereference(ctx, directoryEntriesReader, model_core.Nested(inputRoot, inputRoot.Message.GetInputRootReference()))
		require.NoError(t, err)
		var paths []string
		var flatten func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree])
		flatten = func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree]) {
			var errIter error
			childIndex := uint64(0)
			for node := range model_filesystem.DirectoryAllNodes(ctx, directoryEntriesReader, directory, &errIter) {
				nodePath := prefix + node.Message.GetName()
				if node.Message.WhichKind() == model_filesystem_pb.DirectoryLeaf_Node_Directory_case {
					child, err := model_filesystem.DirectoryGetChild(ctx, directoryEntriesReader, directory, childIndex)
					require.NoError(t, err)
					childIndex++
					paths = append(paths, nodePath+"/")
					flatten(nodePath+"/", child)
				} else if contents := node.Message.GetFile().GetContents(); contents.IsSet() {
					entry, err := model_filesystem.NewFileContentsEntry(model_core.Nested(node, contents))
					require.NoError(t, err)
					data, err := bct.newFileReader().FileReadAll(ctx, entry, 1<<10)
					require.NoError(t, err)
					paths = append(paths, nodePath+": "+string(data))
				} else {
					paths = append(paths, nodePath)
				}
			}
			require.NoError(t, errIter)
		}
		flatten("", rootDirectory)
		return paths, nil
	}

	t.Run("MissingDependencies", func(t *testing.T) {
		_, err := compute(t, true, false, nil)
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
		_, err = compute(t, false, true, nil)
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
		_, err = compute(t, false, false, map[string]bool{"tool1": true})
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
		_, err = compute(t, true, true, map[string]bool{"tool1": true, "tool2": true})
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
	})

	t.Run("Success", func(t *testing.T) {
		// The input root should contain the output directory of
		// the package, containing the param file, the input file,
		// and both tools.
		paths, err := compute(t, false, false, nil)
		require.NoError(t, err)
		require.Equal(t, []string{
			"bazel-out/",
			"bazel-out/none/",
			"bazel-out/none/bin/",
			"bazel-out/none/bin/external/",
			"bazel-out/none/bin/external/main+/",
			"bazel-out/none/bin/external/main+/params-0: --foo",
			"external/",
			"external/main+/",
			"external/main+/input",
			"external/tools+/",
			"external/tools+/tool1",
			"external/tools+/tool1.runfiles/",
			"external/tools+/tool1.runfiles/runfile",
			"external/tools+/tool2",
			"external/tools+/tool2.runfiles/",
			"external/tools+/tool2.runfiles/runfile",
		}, paths)
	})
}
