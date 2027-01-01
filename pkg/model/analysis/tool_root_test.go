package analysis_test

import (
	"context"
	"slices"
	"strings"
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

// testSymlinkEntry is an instance of SymlinkEntry whose target is a
// source file.
type testSymlinkEntry struct {
	path        string
	targetLabel string
}

func newTestListElement(value *model_starlark_pb.ValueBuilder) protorecord.Built[model_starlark_pb.ValueListView] {
	return (&model_starlark_pb.ValueListBuilder{}).SetLeaf(value.Build()).Build()
}

func newTestSourceFileValue(label string) *model_starlark_pb.ValueBuilder {
	return (&model_starlark_pb.ValueBuilder{}).SetFile((&model_starlark_pb.FileBuilder{}).SetLabel(label).Build())
}

func newTestSymlinkElements(entries []testSymlinkEntry) []protorecord.Built[model_starlark_pb.ValueListView] {
	var elements []protorecord.Built[model_starlark_pb.ValueListView]
	for _, entry := range entries {
		elements = append(elements, newTestListElement((&model_starlark_pb.ValueBuilder{}).
			SetStruct((&model_starlark_pb.StructBuilder{}).
				SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).
					SetKeys(protorecord.BuildRepeatedString("path", "target_file")).
					SetValues(protorecord.BuildRepeatedMessage(
						newTestListElement(newStringValue(entry.path)),
						newTestListElement(newTestSourceFileValue(entry.targetLabel)),
					)).Build()).Build())))
	}
	return elements
}

// testRunfiles contains the runfiles of a tool, using the same fields as
// FilesToRunProvider.
type testRunfiles struct {
	files        []protorecord.Built[model_starlark_pb.ValueListView]
	symlinks     []protorecord.Built[model_starlark_pb.ValueListView]
	rootSymlinks []protorecord.Built[model_starlark_pb.ValueListView]
}

// newTestToolFilesToRun returns the value of TargetFilesToRun for a
// target that provides an executable.
func newTestToolFilesToRun(executable protorecord.Built[model_starlark_pb.FileView], r *testRunfiles) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
	return (&model_analysis_pb.TargetFilesToRun_ValueBuilder{}).
		SetExecutable(executable).
		SetRunfilesFiles(newTestSpillableRunfiles(r.files...)).
		SetRunfilesSymlinks(newTestSpillableRunfiles(r.symlinks...)).
		SetRunfilesRootSymlinks(newTestSpillableRunfiles(r.rootSymlinks...))
}

// newTestToolFile returns an output file of target "@@tool+//:tool".
func newTestToolFile(label string) protorecord.Built[model_starlark_pb.FileView] {
	return (&model_starlark_pb.FileBuilder{}).
		SetLabel(label).
		SetOwner((&model_starlark_pb.File_OwnerBuilder{}).
			SetTargetName("tool").
			SetType(model_starlark_pb.File_Owner_FILE).Build()).Build()
}

// newTestNestedDirectory creates a directory hierarchy in which the
// provided contents are placed at a given path.
func newTestNestedDirectory(components []string, contents []*model_filesystem_pb.DirectoryEntryBuilder) []*model_filesystem_pb.DirectoryEntryBuilder {
	for i := len(components) - 1; i >= 0; i-- {
		contents = singleChildDirectoryContents(components[i], contents)
	}
	return contents
}

func TestToolRoot(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)
	directoryEntriesReader := model_parser.LookupParsedObjectReader(
		bct.parsedObjectPoolIngester,
		model_parser.NewProtoObjectParser[model_core.CreatedObjectTree, list_pb.ListView[model_filesystem_pb.DirectoryEntryView]](),
	)

	newToolID := func() protorecord.Built[model_analysis_pb.TargetIdView] {
		return (&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@tool+//:tool").Build()
	}

	// compute the root of tool "@@tool+//:tool", having the provided
	// runfiles.
	computeWithExecutable := func(t *testing.T, executable protorecord.Built[model_starlark_pb.FileView], missingDependencies []string, setRunfiles func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles)) (map[string]string, error) {
		e := NewMockToolRootEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).AnyTimes()
		e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).
			DoAndReturn(func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
				return model_core.CreatedObjectTree(createdObject), nil
			}).AnyTimes()
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true)
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetDirectoryCreationParametersObject(gomock.Any()).Return(bct.newDirectoryCreationParameters(), true)
		e.EXPECT().GetDirectoryAccessParametersObject(gomock.Any()).Return(&model_analysis.DirectoryReaders[model_core.CreatedObjectTree]{
			DirectoryEntries: directoryEntriesReader,
		}, true).AnyTimes()
		e.EXPECT().ReferenceObject(gomock.Any()).
			DoAndReturn(func(entry model_core.MetadataEntry[model_core.CreatedObjectTree]) model_core.CreatedObjectTree {
				return entry.Metadata
			}).AnyTimes()

		// The executable and its repo mapping are both outputs
		// of the tool.
		for name, properties := range map[string]func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_filesystem_pb.FilePropertiesBuilder{
			"tool": func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_filesystem_pb.FilePropertiesBuilder {
				return (&model_filesystem_pb.FilePropertiesBuilder{}).SetIsExecutable(true)
			},
			"tool.runfiles/_repo_mapping": func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_filesystem_pb.FilePropertiesBuilder {
				return (&model_filesystem_pb.FilePropertiesBuilder{}).
					SetContents((&model_filesystem_pb.FileContentsBuilder{}).SetLeaf((&model_filesystem_pb.FilePartBuilder{}).SetChunkReference(attachObject(patcher, newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.Built[wellknown.BytesValueView] {
						return (&wellknown.BytesValueBuilder{}).SetValue([]byte("mapping")).Build()
					})).Build()).SetStats((&model_filesystem_pb.FileContentsStatsBuilder{}).SetTotalSizeBytes(7).Build()).Build()).Build())
			},
		} {
			fileRoot := newBuilderView[model_analysis_pb.FileRoot_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.FileRoot_ValueBuilder {
				components := strings.Split("bazel-out/none/bin/external/tool+/"+name, "/")
				return setTestMessages(&model_analysis_pb.FileRoot_ValueBuilder{}, newTestNestedDirectory(
					components[:len(components)-1],
					newTestDirectory(&testLeaves{
						Files: []*testFileNode{{
							Name:       components[len(components)-1],
							Properties: properties(patcher),
						}},
					}),
				), (*model_analysis_pb.FileRoot_ValueBuilder).SetRootDirectory)
			})
			if slices.Contains(missingDependencies, name) {
				fileRoot = model_core.Message[model_analysis_pb.FileRoot_ValueView, model_core.CreatedObjectTree]{}
			}
			e.EXPECT().GetFileRootValue(
				eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.FileRoot_KeyBuilder {
					return (&model_analysis_pb.FileRoot_KeyBuilder{}).
						SetFile(newTestToolFile("@@tool+//:" + name)).
						SetDirectoryLayout(model_analysis_pb.DirectoryLayout_INPUT_ROOT)
				}),
			).Return(fileRoot).AnyTimes()
		}

		// All source trees contain a single file, except for
		// "data+/dir", which is a directory.
		e.EXPECT().GetSourceTreeValue(gomock.Any()).
			DoAndReturn(func(key *model_analysis_pb.SourceTree_KeyBuilder) model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree] {
				if slices.Contains(missingDependencies, key.GetPath()) {
					return model_core.Message[model_analysis_pb.SourceTree_ValueView, model_core.CreatedObjectTree]{}
				}
				components := strings.Split(key.GetPath(), "/")
				if key.GetPath() == "data+/dir" {
					components = append(components, "nested")
				}
				contents := newTestNestedDirectory(components[:len(components)-1], newTestDirectory(&testLeaves{
					Files: []*testFileNode{{
						Name:       components[len(components)-1],
						Properties: &model_filesystem_pb.FilePropertiesBuilder{},
					}},
				}))
				return newBuilderView[model_analysis_pb.SourceTree_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.SourceTree_ValueBuilder {
					return setTestMessages(&model_analysis_pb.SourceTree_ValueBuilder{}, contents, (*model_analysis_pb.SourceTree_ValueBuilder).SetRootDirectory)
				})
			}).AnyTimes()

		e.EXPECT().GetTargetFilesToRunValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_KeyBuilder {
				return (&model_analysis_pb.TargetFilesToRun_KeyBuilder{}).SetTarget(newToolID())
			}),
		).Return(newBuilderView[model_analysis_pb.TargetFilesToRun_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetFilesToRun_ValueBuilder {
			var r testRunfiles
			setRunfiles(patcher, &r)
			return newTestToolFilesToRun(executable, &r)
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
		// trailing slash. Regular files are denoted by their
		// contents.
		_, metadata := value.Patcher.SortAndSetReferences()
		toolRoot := testMessageBuilderView[model_analysis_pb.ToolRoot_ValueView](
			model_core.NewMessage(value.Message, object.OutgoingReferencesList[model_core.CreatedObjectTree](metadata)),
		)
		fileReader := bct.newFileReader()
		flattened := map[string]string{}
		var flatten func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree])
		flatten = func(prefix string, directory model_core.Message[protorecord.RepeatedMessage[model_filesystem_pb.DirectoryEntryView], model_core.CreatedObjectTree]) {
			if _, runfilesPath, ok := strings.Cut(prefix, ".runfiles/"); ok && directory.Message.IsEmpty() {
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
				} else if _, runfilesPath, ok := strings.Cut(nodePath, ".runfiles/"); ok {
					if node.Message.WhichKind() == model_filesystem_pb.DirectoryLeaf_Node_Symlink_case {
						flattened[runfilesPath] = node.Message.GetSymlink().GetTarget()
					} else {
						fileContents, err := model_filesystem.NewFileContentsEntry(model_core.Nested(node, node.Message.GetFile().GetContents()))
						require.NoError(t, err)
						contents, err := fileReader.FileReadAll(ctx, fileContents, 1<<20)
						require.NoError(t, err)
						flattened[runfilesPath] = string(contents)
					}
				}
			}
			require.NoError(t, errIter)
		}
		flatten("", model_core.Nested(toolRoot, toolRoot.Message.GetRootDirectory()))
		return flattened, nil
	}
	compute := func(t *testing.T, setRunfiles func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles)) (map[string]string, error) {
		return computeWithExecutable(t, newTestToolFile("@@tool+//:tool"), nil, setRunfiles)
	}

	t.Run("NoRunfiles", func(t *testing.T) {
		// The runfiles directory should be created, even if the
		// target does not provide any runfiles. Tests need to be
		// launched from within this directory.
		runfiles, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
		})
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			"_main/":        "",
			"_repo_mapping": "mapping",
		}, runfiles)
	})

	t.Run("Symlinks", func(t *testing.T) {
		// Paths of symlinks should be relative to the directory
		// of the main workspace, while those of root symlinks
		// should be relative to the runfiles directory.
		runfiles, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.files = []protorecord.Built[model_starlark_pb.ValueListView]{
				newTestListElement(newTestSourceFileValue("@@data+//:regular")),
			}
			r.symlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "a/link", targetLabel: "@@data+//pkg:file"},
				{path: "dir_link", targetLabel: "@@data+//:dir"},
			})
			r.rootSymlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "root_link", targetLabel: "@@data+//pkg:file"},
				{path: "data+/pkg/sibling", targetLabel: "@@data+//pkg:file"},
			})
		})
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			"_main/a/link":      "../../data+/pkg/file",
			"_main/dir_link":    "../data+/dir",
			"_repo_mapping":     "mapping",
			"data+/dir/nested":  "",
			"data+/pkg/file":    "",
			"data+/pkg/sibling": "file",
			"data+/regular":     "",
			"root_link":         "data+/pkg/file",
		}, runfiles)
	})

	t.Run("ShortPath", func(t *testing.T) {
		// Rules may use File.short_path as the path of a
		// symlink. This should leave the directory of the main
		// workspace. If the path is identical to that of the
		// target, no symlink should be created, as it would
		// refer to itself.
		runfiles, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.symlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "../data+/pkg/file", targetLabel: "@@data+//pkg:file"},
				{path: "../other+/file", targetLabel: "@@data+//pkg:file"},
			})
		})
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			"_main/":         "",
			"_repo_mapping":  "mapping",
			"data+/pkg/file": "",
			"other+/file":    "../data+/pkg/file",
		}, runfiles)
	})

	t.Run("NestedDepset", func(t *testing.T) {
		// Depsets may contain the same list multiple times. This
		// should not be reported as a conflict.
		runfiles, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			nested := newObject(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) protorecord.Built[list_pb.ListView[model_starlark_pb.ValueListView]] {
				return (&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
					SetElements(protorecord.BuildRepeatedMessage(newTestSymlinkElements([]testSymlinkEntry{
						{path: "link", targetLabel: "@@data+//pkg:file"},
					})...)).Build()
			})
			newParent := func() protorecord.Built[model_starlark_pb.ValueListView] {
				return (&model_starlark_pb.ValueListBuilder{}).
					SetParent((&model_core_btree_pb.Node_ParentBuilder[model_starlark_pb.ValueView, model_starlark_pb.ValueListSummaryView]{}).
						SetReference(attachObject(patcher, nested).Build()).Build()).Build()
			}
			r.symlinks = append(
				[]protorecord.Built[model_starlark_pb.ValueListView]{newParent(), newParent()},
				newTestSymlinkElements([]testSymlinkEntry{{path: "link", targetLabel: "@@data+//pkg:file"}})...,
			)
		})
		require.NoError(t, err)
		require.Equal(t, map[string]string{
			"_main/link":     "../data+/pkg/file",
			"_repo_mapping":  "mapping",
			"data+/pkg/file": "",
		}, runfiles)
	})

	t.Run("ConflictingSymlinks", func(t *testing.T) {
		_, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.symlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "link", targetLabel: "@@data+//:a"},
			})
			r.rootSymlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "_main/link", targetLabel: "@@data+//:b"},
			})
		})
		require.ErrorContains(t, err, "Conflicting files or symbolic links at \"bazel-out/none/bin/external/tool+/tool.runfiles/_main/link\"")
	})

	t.Run("ConflictingFile", func(t *testing.T) {
		_, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.files = []protorecord.Built[model_starlark_pb.ValueListView]{
				newTestListElement(newTestSourceFileValue("@@data+//:a")),
			}
			r.rootSymlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "data+/a", targetLabel: "@@data+//:b"},
			})
		})
		require.ErrorContains(t, err, "Conflicting files or symbolic links at \"bazel-out/none/bin/external/tool+/tool.runfiles/data+/a\"")
	})

	t.Run("InvalidPath", func(t *testing.T) {
		for _, tc := range []struct {
			path          string
			expectedError string
		}{
			{"/absolute", "failed to resolve path of symlink \"/absolute\""},
			{"..", "path of symlink \"..\" resolves to the runfiles directory"},
		} {
			_, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
				r.symlinks = newTestSymlinkElements([]testSymlinkEntry{
					{path: tc.path, targetLabel: "@@data+//:a"},
				})
			})
			require.ErrorContains(t, err, tc.expectedError)
		}
	})

	t.Run("MissingDependency", func(t *testing.T) {
		_, err := computeWithExecutable(t, newTestToolFile("@@tool+//:tool"), []string{"data+/a"}, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.symlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "a", targetLabel: "@@data+//:a"},
			})
		})
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
	})

	t.Run("SourceExecutable", func(t *testing.T) {
		_, err := computeWithExecutable(t, (&model_starlark_pb.FileBuilder{}).SetLabel("@@tool+//:tool").Build(), nil, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {})
		require.EqualError(t, err, "executable \"@@tool+//:tool\" is a source file, which cannot have a runfiles directory")
	})

	t.Run("RepoMappingMissingDependency", func(t *testing.T) {
		_, err := computeWithExecutable(t, newTestToolFile("@@tool+//:tool"), []string{"tool.runfiles/_repo_mapping"}, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {})
		require.ErrorIs(t, err, evaluation.ErrMissingDependency)
	})

	t.Run("RepoMappingConflict", func(t *testing.T) {
		// Rules should not be able to provide their own repo
		// mapping.
		_, err := compute(t, func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree], r *testRunfiles) {
			r.rootSymlinks = newTestSymlinkElements([]testSymlinkEntry{
				{path: "_repo_mapping", targetLabel: "@@data+//:a"},
			})
		})
		require.ErrorContains(t, err, "Conflicting files or symbolic links at \"bazel-out/none/bin/external/tool+/tool.runfiles/_repo_mapping\"")
	})
}
