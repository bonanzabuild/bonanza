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

func TestLabelAttrFiles(t *testing.T) {
	valueReaders := &model_starlark.ValueReaders[object.LocalReference]{}
	thread := eval.NewThread(t.Context(), eval.Universe())
	thread.SetLocal(model_starlark.ValueDecodingOptionsKey, &model_starlark.ValueDecodingOptions[object.LocalReference]{
		Readers: valueReaders,
	})

	// compute returns the values of ctx.file and ctx.files for an
	// attr named "x" that refers to a single target, whose
	// DefaultInfo.files contains files with the provided labels.
	// Values that are not set are returned as nil.
	compute := func(t *testing.T, attr *model_starlark_pb.AttrBuilder, fileLabels ...string) (eval.Value, eval.Value, error) {
		files := newLabelAttrFiles[object.LocalReference, model_core.CreatedObjectTree](t.Context(), thread, valueReaders)
		collector := files.newAttr(protorecord.ToView((&model_starlark_pb.NamedAttrBuilder{}).
			SetName("x").
			SetAttr(attr.Build()).Build()))
		elements := make([]protorecord.Built[model_starlark_pb.ValueListView], 0, len(fileLabels))
		for _, fileLabel := range fileLabels {
			elements = append(elements, (&model_starlark_pb.ValueListBuilder{}).
				SetLeaf((&model_starlark_pb.ValueBuilder{}).
					SetFile((&model_starlark_pb.FileBuilder{}).
						SetLabel(fileLabel).Build()).Build()).Build())
		}
		targetProviders := model_core.NewSimpleMessage[object.LocalReference](protorecord.ToView((&model_analysis_pb.TargetProviders_ValueBuilder{}).
			SetProviderInstances(protorecord.BuildRepeatedMessage((&model_starlark_pb.StructBuilder{}).
				SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).
					SetKeys(protorecord.BuildRepeatedString("files")).
					SetValues(protorecord.BuildRepeatedMessage((&model_starlark_pb.ValueListBuilder{}).
						SetLeaf((&model_starlark_pb.ValueBuilder{}).
							SetDepset((&model_starlark_pb.DepsetBuilder{}).
								SetElements(protorecord.BuildRepeatedMessage(elements...)).Build()).Build()).Build())).Build()).
				SetProviderInstanceProperties((&model_starlark_pb.Provider_InstancePropertiesBuilder{}).
					SetProviderIdentifier(defaultInfoProviderIdentifier.String()).Build()).Build())).Build()))
		require.NoError(t, collector.addTarget(
			"@@main+//:target",
			model_core.Nested(targetProviders, targetProviders.Message.GetProviderInstances()),
		))
		if err := collector.finish(); err != nil {
			return nil, nil, err
		}
		file, _ := files.fileValues["x"].(eval.Value)
		filesList, _ := files.filesValues["x"].(eval.Value)
		return file, filesList, nil
	}

	labelOptions := (&model_starlark_pb.Attr_LabelOptionsBuilder{}).Build()
	singleFileAttr := (&model_starlark_pb.AttrBuilder{}).
		SetLabel((&model_starlark_pb.Attr_LabelTypeBuilder{}).
			SetValueOptions(labelOptions).
			SetAllowSingleFile(true).Build())
	requireFiles := func(t *testing.T, expectedLabels []string, value eval.Value) {
		require.NotNil(t, value)
		elements, err := eval.Elements(thread, value)
		require.NoError(t, err)
		labels := []string{}
		for _, element := range elements {
			file, ok := element.(*model_starlark.File[object.LocalReference, model_core.CreatedObjectTree])
			require.True(t, ok)
			labels = append(labels, file.GetDefinition().Message.GetLabel())
		}
		require.Equal(t, expectedLabels, labels)
	}

	t.Run("NotSingleFile", func(t *testing.T) {
		// If allow_single_file is not set, only ctx.files should
		// be set.
		file, files, err := compute(
			t,
			(&model_starlark_pb.AttrBuilder{}).
				SetLabel((&model_starlark_pb.Attr_LabelTypeBuilder{}).
					SetValueOptions(labelOptions).Build()),
			"@@main+//:a.txt",
			"@@main+//:b.txt",
		)
		require.NoError(t, err)
		require.Nil(t, file)
		requireFiles(t, []string{"@@main+//:a.txt", "@@main+//:b.txt"}, files)
	})

	t.Run("SingleFile", func(t *testing.T) {
		// Like in Bazel, both ctx.file and ctx.files should be
		// set if allow_single_file is set.
		file, files, err := compute(t, singleFileAttr, "@@main+//:a.txt")
		require.NoError(t, err)
		requireFiles(t, []string{"@@main+//:a.txt"}, eval.NewList([]eval.Value{file}))
		requireFiles(t, []string{"@@main+//:a.txt"}, files)
	})

	t.Run("SingleFileNoFiles", func(t *testing.T) {
		file, files, err := compute(t, singleFileAttr)
		require.NoError(t, err)
		require.Equal(t, eval.None, file)
		requireFiles(t, []string{}, files)
	})

	t.Run("SingleFileMultipleFiles", func(t *testing.T) {
		_, _, err := compute(t, singleFileAttr, "@@main+//:a.txt", "@@main+//:b.txt")
		require.EqualError(t, err, "attr \"x\" has allow_single_file=True, but its value expands to 2 targets")
	})
}
