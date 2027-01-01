package analysis

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

func TestActionTools(t *testing.T) {
	type (
		file   = model_starlark.File[object.LocalReference, model_core.ReferenceMetadata]
		depset = model_starlark.Depset[object.LocalReference, model_core.ReferenceMetadata]
		tools  = actionTools[object.LocalReference, model_core.ReferenceMetadata]
	)
	thread := eval.NewThread(t.Context(), eval.Universe())
	rc := &targetContext[object.LocalReference, model_core.ReferenceMetadata]{}

	newVariant := func(aspects ...string) protorecord.Built[model_starlark_pb.TargetVariantView] {
		var appliedAspects []protorecord.Built[model_starlark_pb.AppliedAspectView]
		for _, aspect := range aspects {
			appliedAspects = append(appliedAspects, (&model_starlark_pb.AppliedAspectBuilder{}).SetIdentifier(aspect).Build())
		}
		return (&model_starlark_pb.TargetVariantBuilder{}).
			SetAspects(protorecord.BuildRepeatedMessage(appliedAspects...)).
			Build()
	}
	newOutputFile := func(label, owner string, aspects ...string) *file {
		return model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](
			newOwnedFileView(
				model_core.NewSimpleMessage[object.LocalReference](protorecord.ToView(newVariant(aspects...))),
				owner,
				model_starlark_pb.File_Owner_FILE,
				label,
			),
		)
	}
	sourceFile := model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](
		model_core.NewSimpleMessage[object.LocalReference](
			protorecord.ToView((&model_starlark_pb.FileBuilder{}).SetLabel("@@foo+//:source").Build()),
		),
	)
	newDepset := func(elements ...eval.Value) *depset {
		contents, err := model_starlark.NewDepsetContents[object.LocalReference, model_core.ReferenceMetadata](thread, elements, nil, model_starlark_pb.Depset_DEFAULT)
		require.NoError(t, err)
		return model_starlark.NewDepset(contents, func() []byte { return []byte{1} })
	}
	newFilesToRunProvider := func(executable *file, files, symlinks, rootSymlinks *depset) any {
		return model_starlark.NewStructFromDict[object.LocalReference, model_core.ReferenceMetadata](nil, map[string]any{
			"executable":              executable,
			"_runfiles_files":         files,
			"_runfiles_symlinks":      symlinks,
			"_runfiles_root_symlinks": rootSymlinks,
		})
	}

	t.Run("WithoutRunfiles", func(t *testing.T) {
		// Tools without any runfiles should be treated as
		// regular inputs. This matters for predeclared output
		// files, as the target that owns them may provide a
		// different executable, or none at all.
		predeclaredOutputFile := newOutputFile("@@foo+//:tool.sh", "my_genrule")
		var at tools
		for _, tool := range []any{
			sourceFile,
			newFilesToRunProvider(predeclaredOutputFile, newDepset(), newDepset(), newDepset()),
		} {
			_, err := at.add(rc, thread, tool)
			require.NoError(t, err)
		}
		require.Equal(t, []eval.Value{sourceFile, predeclaredOutputFile}, at.inputs)
		require.Empty(t, at.executables)
	})

	t.Run("WithRunfiles", func(t *testing.T) {
		// Tools should be identified by the target that created
		// the executable. They should be sorted by label and
		// deduplicated, while taking the variant into account.
		var at tools
		for _, tool := range []any{
			newFilesToRunProvider(newOutputFile("@@foo+//:b_/b", "b"), newDepset(sourceFile), newDepset(), newDepset()),
			newFilesToRunProvider(newOutputFile("@@foo+//pkg:a.sh", "a"), newDepset(), newDepset(sourceFile), newDepset()),
			newFilesToRunProvider(newOutputFile("@@foo+//:b_/b", "b"), newDepset(sourceFile), newDepset(), newDepset()),
			newFilesToRunProvider(newOutputFile("@@foo+//:b_/b", "b", "@@foo+//:x.bzl%x"), newDepset(), newDepset(), newDepset(sourceFile)),
			newFilesToRunProvider(newOutputFile("@@bar+//:c.sh", "c"), newDepset(sourceFile), newDepset(), newDepset()),
		} {
			_, err := at.add(rc, thread, tool)
			require.NoError(t, err)
		}
		require.Empty(t, at.inputs)

		patcher := model_core.NewReferencePatcher[model_core.ReferenceMetadata]()
		targets, err := at.getTargets(nil, patcher)
		require.NoError(t, err)
		definition := protorecord.ToView((&model_analysis_pb.TargetActionDefinitionBuilder{}).
			SetTools(protorecord.BuildRepeatedMessage(targets...)).
			Build())
		expectedDefinition := protorecord.ToView((&model_analysis_pb.TargetActionDefinitionBuilder{}).
			SetTools(protorecord.BuildRepeatedMessage(
				(&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@bar+//:c").SetVariant(newVariant()).Build(),
				(&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@foo+//:b").SetVariant(newVariant()).Build(),
				(&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@foo+//:b").SetVariant(newVariant("@@foo+//:x.bzl%x")).Build(),
				(&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@foo+//pkg:a").SetVariant(newVariant()).Build(),
			)).
			Build())
		require.Equal(t, expectedDefinition.Raw(), definition.Raw())
	})

	t.Run("SourceFileWithRunfiles", func(t *testing.T) {
		var at tools
		_, err := at.add(rc, thread, newFilesToRunProvider(sourceFile, newDepset(sourceFile), newDepset(), newDepset()))
		require.EqualError(t, err, "executable \"@@foo+//:source\" has runfiles, even though it is a source file")
	})
}
