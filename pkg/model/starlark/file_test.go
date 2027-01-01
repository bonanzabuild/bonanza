package starlark_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/syntax"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

func newTestSourceFile(label string) model_core.Message[model_starlark_pb.FileView, object.LocalReference] {
	return model_core.NewSimpleMessage[object.LocalReference](
		protorecord.ToView((&model_starlark_pb.FileBuilder{}).SetLabel(label).Build()),
	)
}

func newTestOutputFile(label string) model_core.Message[model_starlark_pb.FileView, object.LocalReference] {
	return model_core.NewSimpleMessage[object.LocalReference](
		protorecord.ToView(
			(&model_starlark_pb.FileBuilder{}).
				SetLabel(label).
				SetOwner((&model_starlark_pb.File_OwnerBuilder{}).
					SetTargetName("target").
					SetType(model_starlark_pb.File_Owner_DIRECTORY).Build()).
				Build(),
		),
	)
}

func TestFileAttr(t *testing.T) {
	var treeRelativePath *path.Trace
	treeRelativePath = treeRelativePath.
		Append(path.MustNewComponent("x")).
		Append(path.MustNewComponent("y.tar.gz"))

	for name, testCase := range map[string]struct {
		file             model_core.Message[model_starlark_pb.FileView, object.LocalReference]
		treeRelativePath *path.Trace
		basename         string
		dirname          string
		extension        string
		path             string
		root             string
		shortPath        string
	}{
		"SourceFileInRootPackage": {
			file:      newTestSourceFile("@@a+//:b.txt"),
			basename:  "b.txt",
			dirname:   "external/a+",
			extension: "txt",
			path:      "external/a+/b.txt",
			root:      "",
			shortPath: "../a+/b.txt",
		},
		"SourceFile": {
			file:      newTestSourceFile("@@a+//b/c:d/e"),
			basename:  "e",
			dirname:   "external/a+/b/c/d",
			extension: "",
			path:      "external/a+/b/c/d/e",
			root:      "",
			shortPath: "../a+/b/c/d/e",
		},
		"OutputFile": {
			file:      newTestOutputFile("@@a+//b/c:d/e.o"),
			basename:  "e.o",
			dirname:   "bazel-out/none/bin/external/a+/b/c/d",
			extension: "o",
			path:      "bazel-out/none/bin/external/a+/b/c/d/e.o",
			root:      "bazel-out/none/bin",
			shortPath: "../a+/b/c/d/e.o",
		},
		"FileInOutputDirectory": {
			file:             newTestOutputFile("@@a+//b:c"),
			treeRelativePath: treeRelativePath,
			basename:         "y.tar.gz",
			dirname:          "bazel-out/none/bin/external/a+/b/c/x",
			extension:        "gz",
			path:             "bazel-out/none/bin/external/a+/b/c/x/y.tar.gz",
			root:             "bazel-out/none/bin",
			shortPath:        "../a+/b/c/x/y.tar.gz",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](testCase.file).
				WithTreeRelativePath(testCase.treeRelativePath)
			for attr, expected := range map[string]string{
				"basename":   testCase.basename,
				"dirname":    testCase.dirname,
				"extension":  testCase.extension,
				"path":       testCase.path,
				"short_path": testCase.shortPath,
			} {
				value, err := f.Attr(nil, attr)
				require.NoError(t, err, attr)
				require.Equal(t, eval.String(expected), value, attr)
			}

			root, err := f.Attr(nil, "root")
			require.NoError(t, err)
			rootPath, err := root.(eval.HasAttrs).Attr(nil, "path")
			require.NoError(t, err)
			require.Equal(t, eval.String(testCase.root), rootPath)
		})
	}
}

func TestFileAttrRunfilesRepoMapping(t *testing.T) {
	newFile := func(definition model_core.Message[model_starlark_pb.FileView, object.LocalReference]) *model_starlark.File[object.LocalReference, model_core.ReferenceMetadata] {
		return model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](definition)
	}

	t.Run("SourceFile", func(t *testing.T) {
		repoMapping, err := newFile(newTestSourceFile("@@a+//b:c")).Attr(nil, "runfiles_repo_mapping")
		require.NoError(t, err)
		require.Equal(t, eval.None, repoMapping)
	})

	t.Run("OutputFile", func(t *testing.T) {
		// The resulting file should have the same owner,
		// including its configuration.
		newOutputFile := func(label string) *model_starlark.File[object.LocalReference, model_core.ReferenceMetadata] {
			return newFile(model_core.NewSimpleMessage[object.LocalReference](
				protorecord.ToView(
					(&model_starlark_pb.FileBuilder{}).
						SetLabel(label).
						SetOwner((&model_starlark_pb.File_OwnerBuilder{}).
							SetVariant((&model_starlark_pb.TargetVariantBuilder{}).Build()).
							SetTargetName("target").
							SetType(model_starlark_pb.File_Owner_FILE).Build()).
						Build(),
				),
			))
		}
		repoMapping, err := newOutputFile("@@a+//b:c/d").Attr(nil, "runfiles_repo_mapping")
		require.NoError(t, err)
		equal, err := newOutputFile("@@a+//b:c/d.runfiles/_repo_mapping").CompareSameType(nil, syntax.EQL, repoMapping, 1)
		require.NoError(t, err)
		require.True(t, equal)
	})
}
