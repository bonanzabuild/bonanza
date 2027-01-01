package analysis_test

import (
	"context"
	"slices"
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
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

// TestFileRootRunfilesRepoMapping tests the construction of
// _repo_mapping files by ComputeFileRootValue(). As no expectations are
// set for obtaining the contents of runfiles, it also ensures that the
// repo mapping can be computed without building them.
func TestFileRootRunfilesRepoMapping(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)
	directoryEntriesReader := model_parser.LookupParsedObjectReader(
		bct.parsedObjectPoolIngester,
		model_parser.NewProtoObjectParser[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]](),
	)

	type testCase struct {
		directoryLayout     model_analysis_pb.DirectoryLayout
		transitiveRepos     []string
		missingDependencies []string
		setRunfiles         func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles)
	}

	// compute the repo mapping of tool "@@tool+//:tool". It returns
	// the path of the resulting file and its contents.
	compute := func(t *testing.T, tc testCase) (string, string, error) {
		e := NewMockFileRootEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).AnyTimes()
		e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
				return model_core.CreatedObjectTree(createdObject), nil
			}).AnyTimes()
		e.EXPECT().ReferenceObject(gomock.Any()).
			DoAndReturn(func(entry model_core.MetadataEntry[model_core.CreatedObjectTree]) model_core.CreatedObjectTree {
				return entry.Metadata
			}).AnyTimes()
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true)
		e.EXPECT().GetDirectoryCreationParametersObject(gomock.Any()).Return(bct.newDirectoryCreationParameters(), true)
		e.EXPECT().GetDirectoryAccessParametersObject(gomock.Any()).Return(&model_analysis.DirectoryReaders[model_core.CreatedObjectTree]{
			DirectoryEntries: directoryEntriesReader,
		}, true)
		e.EXPECT().GetFileCreationParametersObject(gomock.Any()).Return(bct.newFileCreationParameters(), true)

		// Module "tool" depends on modules "data" and "other".
		// The latter uses a custom repo name. It also uses a
		// repo that is created by the module extension that is
		// declared by module "other".
		//
		// Within the module extension, apparent repo "data"
		// refers to a repo created by the module extension, as
		// opposed to the module having the same name.
		e.EXPECT().GetModuleRepoMappingValue(gomock.Any()).
			DoAndReturn(func(key *model_analysis_pb.ModuleRepoMapping_KeyBuilder) model_core.Message[model_analysis_pb.ModuleRepoMapping_ValueView, model_core.CreatedObjectTree] {
				if slices.Contains(tc.missingDependencies, key.GetModuleInstance()) {
					return model_core.Message[model_analysis_pb.ModuleRepoMapping_ValueView, model_core.CreatedObjectTree]{}
				}
				mappings := map[string][]*model_analysis_pb.RepoMappingBuilder{
					"data+": {
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("data"),
					},
					"other+": {
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("data"),
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("other"),
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("tool"),
					},
					"tool+": {
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("data"),
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("extension_b").SetToCanonicalRepo("other++abcdef+ext+b"),
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("my_other").SetToCanonicalRepo("other+"),
						(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("tool"),
					},
				}[key.GetModuleInstance()]
				require.NotEmpty(t, mappings, "Unexpected module instance %#v", key.GetModuleInstance())
				return testMessageBuilderView[model_analysis_pb.ModuleRepoMapping_ValueView](
					model_core.NewSimpleMessage[model_core.CreatedObjectTree](
						(&model_analysis_pb.ModuleRepoMapping_ValueBuilder{}).SetMappings(protorecord.BuildAll(mappings)),
					),
				)
			}).AnyTimes()
		e.EXPECT().GetModuleExtensionRepoMappingValue(gomock.Any()).
			DoAndReturn(func(key *model_analysis_pb.ModuleExtensionRepoMapping_KeyBuilder) model_core.Message[model_analysis_pb.ModuleExtensionRepoMapping_ValueView, model_core.CreatedObjectTree] {
				if slices.Contains(tc.missingDependencies, key.GetModuleExtension()) {
					return model_core.Message[model_analysis_pb.ModuleExtensionRepoMapping_ValueView, model_core.CreatedObjectTree]{}
				}
				require.Equal(t, "other++abcdef+ext", key.GetModuleExtension())
				var mappings []protorecord.Built[model_analysis_pb.ModuleExtensionRepoMapping_Value_RepoMappingNodeView]
				for _, mapping := range []*model_analysis_pb.RepoMappingBuilder{
					(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("a"),
					(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("b"),
					(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("data"),
					(&model_analysis_pb.RepoMappingBuilder{}).SetFromApparentRepo("injected").SetToCanonicalRepo("data+"),
				} {
					mappings = append(mappings, (&model_analysis_pb.ModuleExtensionRepoMapping_Value_RepoMappingNodeBuilder{}).SetLeaf(mapping.Build()).Build())
				}
				return testMessageBuilderView[model_analysis_pb.ModuleExtensionRepoMapping_ValueView](
					model_core.NewSimpleMessage[model_core.CreatedObjectTree](
						(&model_analysis_pb.ModuleExtensionRepoMapping_ValueBuilder{}).SetMappings(protorecord.BuildRepeatedMessage(mappings...)),
					),
				)
			}).AnyTimes()

		newToolID := func() protorecord.Built[model_analysis_pb.TargetIdView] {
			return (&model_analysis_pb.TargetIdBuilder{}).
				SetLabel("@@tool+//:tool").Build()
		}
		e.EXPECT().GetTargetOutputValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetOutput_KeyBuilder {
				return (&model_analysis_pb.TargetOutput_KeyBuilder{}).
					SetTarget(newToolID()).
					SetPackageRelativePath("tool.runfiles/_repo_mapping")
			}),
		).Return(newBuilderView[model_analysis_pb.TargetOutput_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetOutput_ValueBuilder {
			return (&model_analysis_pb.TargetOutput_ValueBuilder{}).
				SetDefinition((&model_analysis_pb.TargetOutputDefinitionBuilder{}).
					SetRunfilesRepoMapping((&wellknown.EmptyBuilder{}).Build()).Build())
		}))
		e.EXPECT().GetTargetFilesToRunValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_KeyBuilder {
				return (&model_analysis_pb.TargetFilesToRun_KeyBuilder{}).SetTarget(newToolID())
			}),
		).Return(newBuilderView[model_analysis_pb.TargetFilesToRun_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			var r testRunfiles
			tc.setRunfiles(patcher, &r)
			return newTestToolFilesToRun(newTestToolFile("@@tool+//:tool"), &r)
		}))
		e.EXPECT().GetTargetTransitiveReposValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetTransitiveRepos_KeyBuilder {
				return (&model_analysis_pb.TargetTransitiveRepos_KeyBuilder{}).SetTarget(newToolID())
			}),
		).Return(newBuilderView[model_analysis_pb.TargetTransitiveRepos_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetTransitiveRepos_ValueBuilder {
			return (&model_analysis_pb.TargetTransitiveRepos_ValueBuilder{}).
				SetTransitiveRepos(newTestRepoNameList(tc.transitiveRepos...))
		}))

		value, err := bct.computer.ComputeFileRootValue(
			ctx,
			newBuilderView[model_analysis_pb.FileRoot_KeyView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.FileRoot_KeyBuilder {
				return (&model_analysis_pb.FileRoot_KeyBuilder{}).
					SetFile(newTestToolFile("@@tool+//:tool.runfiles/_repo_mapping")).
					SetDirectoryLayout(tc.directoryLayout)
			}),
			e,
		)
		if err != nil {
			return "", "", err
		}

		// The resulting directory hierarchy should only contain
		// the repo mapping.
		_, metadata := value.Patcher.SortAndSetReferences()
		fileRoot := testMessageBuilderView[model_analysis_pb.FileRoot_ValueView](
			model_core.NewMessage(value.Message, object.OutgoingReferencesList[model_core.CreatedObjectTree](metadata)),
		)
		directory := model_core.Nested(fileRoot, fileRoot.Message.GetRootDirectory())
		filePath := ""
		for {
			var errIter error
			nodes := slices.Collect(model_filesystem.DirectoryAllNodes(ctx, directoryEntriesReader, directory, &errIter))
			require.NoError(t, errIter)
			require.Len(t, nodes, 1)
			node := nodes[0]
			filePath += "/" + node.Message.GetName()
			if node.Message.WhichKind() == model_filesystem_pb.DirectoryLeaf_Node_File_case {
				require.False(t, node.Message.GetFile().GetIsExecutable())
				fileContents, err := model_filesystem.NewFileContentsEntry(model_core.Nested(node, node.Message.GetFile().GetContents()))
				require.NoError(t, err)
				contents, err := bct.newFileReader().FileReadAll(ctx, fileContents, 1<<20)
				require.NoError(t, err)
				return filePath, string(contents), nil
			}
			directory, err = model_filesystem.DirectoryGetChild(ctx, directoryEntriesReader, directory, 0)
			require.NoError(t, err)
		}
	}
	allTransitiveRepos := []string{"data+", "other+", "other++abcdef+ext+a", "other++abcdef+ext+b", "tool+"}

	t.Run("DirectoryLayout", func(t *testing.T) {
		for directoryLayout, expectedPath := range map[model_analysis_pb.DirectoryLayout]string{
			model_analysis_pb.DirectoryLayout_INPUT_ROOT: "/bazel-out/none/bin/external/tool+/tool.runfiles/_repo_mapping",
			model_analysis_pb.DirectoryLayout_RUNFILES:   "/tool+/tool.runfiles/_repo_mapping",
		} {
			filePath, contents, err := compute(t, testCase{
				directoryLayout: directoryLayout,
				transitiveRepos: []string{"tool+"},
				setRunfiles: func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
					r.files = []protorecord.Built[model_starlark_pb.ValueListView]{
						newTestListElement((&model_starlark_pb.ValueBuilder{}).SetFile(newTestToolFile("@@tool+//:tool"))),
					}
				},
			})
			require.NoError(t, err)
			require.Equal(t, expectedPath, filePath)
			require.Equal(t, "tool+,tool,tool+\n", contents)
		}
	})

	t.Run("NoRunfiles", func(t *testing.T) {
		_, contents, err := compute(t, testCase{
			directoryLayout: model_analysis_pb.DirectoryLayout_INPUT_ROOT,
			transitiveRepos: allTransitiveRepos,
			setRunfiles:     func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {},
		})
		require.NoError(t, err)
		require.Empty(t, contents)
	})

	t.Run("TransitiveRepos", func(t *testing.T) {
		// Lines should be generated for all transitive repos of
		// the target. Repos that are not part of the runfiles
		// directory (i.e., "other+" and "other++abcdef+ext+a")
		// should not be referenced.
		//
		// Repos created by module extensions should also be able
		// to refer to repos that are visible to the module
		// declaring the extension. However, apparent repo "data"
		// should not resolve to "data+", as it is shadowed by a
		// repo of the module extension.
		_, contents, err := compute(t, testCase{
			directoryLayout: model_analysis_pb.DirectoryLayout_INPUT_ROOT,
			transitiveRepos: allTransitiveRepos,
			setRunfiles: func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
				// Files may be stored in a nested list.
				nested := newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.Built[list_pb.ListView[model_starlark_pb.ValueListView]] {
					return (&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
						SetElements(protorecord.BuildRepeatedMessage(
							newTestListElement(newTestSourceFileValue("@@data+//:regular")),
							newTestListElement(newTestSourceFileValue("@@other++abcdef+ext+b//:regular")),
						)).Build()
				})
				r.files = []protorecord.Built[model_starlark_pb.ValueListView]{
					(&model_starlark_pb.ValueListBuilder{}).
						SetParent((&model_core_btree_pb.Node_ParentBuilder[model_starlark_pb.ValueView, model_starlark_pb.ValueListSummaryView]{}).
							SetReference(attachObject(patcher, nested).Build()).Build()).Build(),
					newTestListElement(newTestSourceFileValue("@@tool+//:regular")),
				}
			},
		})
		require.NoError(t, err)
		require.Equal(
			t,
			"data+,data,data+\n"+
				"other+,data,data+\n"+
				"other+,tool,tool+\n"+
				"other++abcdef+ext+a,b,other++abcdef+ext+b\n"+
				"other++abcdef+ext+a,injected,data+\n"+
				"other++abcdef+ext+a,tool,tool+\n"+
				"other++abcdef+ext+b,b,other++abcdef+ext+b\n"+
				"other++abcdef+ext+b,injected,data+\n"+
				"other++abcdef+ext+b,tool,tool+\n"+
				"tool+,data,data+\n"+
				"tool+,extension_b,other++abcdef+ext+b\n"+
				"tool+,tool,tool+\n",
			contents,
		)
	})

	t.Run("Symlinks", func(t *testing.T) {
		// Both the location of a symlink and that of its target
		// should be considered, as they are both placed in the
		// runfiles directory.
		newSymlinks := func(path string) []protorecord.Built[model_starlark_pb.ValueListView] {
			return newTestSymlinkElements([]testSymlinkEntry{{path: path, targetLabel: "@@data+//pkg:file"}})
		}
		for name, tc := range map[string]struct {
			runfiles testRunfiles
			expected string
		}{
			"MainWorkspace": {
				runfiles: testRunfiles{symlinks: newSymlinks("link")},
				expected: "tool+,data,data+\n",
			},
			"ShortPath": {
				runfiles: testRunfiles{symlinks: newSymlinks("../other+/link")},
				expected: "tool+,data,data+\ntool+,my_other,other+\n",
			},
			"Root": {
				runfiles: testRunfiles{rootSymlinks: newSymlinks("other+/link")},
				expected: "tool+,data,data+\ntool+,my_other,other+\n",
			},
		} {
			t.Run(name, func(t *testing.T) {
				_, contents, err := compute(t, testCase{
					directoryLayout: model_analysis_pb.DirectoryLayout_INPUT_ROOT,
					transitiveRepos: []string{"tool+"},
					setRunfiles: func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
						*r = tc.runfiles
					},
				})
				require.NoError(t, err)
				require.Equal(t, tc.expected, contents)
			})
		}
	})

	t.Run("MissingDependency", func(t *testing.T) {
		for _, missingDependency := range []string{"data+", "other+", "other++abcdef+ext"} {
			_, _, err := compute(t, testCase{
				directoryLayout:     model_analysis_pb.DirectoryLayout_INPUT_ROOT,
				transitiveRepos:     allTransitiveRepos,
				missingDependencies: []string{missingDependency},
				setRunfiles:         func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {},
			})
			require.ErrorIs(t, err, evaluation.ErrMissingDependency)
		}
	})
}
