package build

import (
	"bytes"
	"slices"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_core_spill_pb "bonanza.build/pkg/proto/model/core/spill"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	model_filesystem_pb "bonanza.build/pkg/proto/model/filesystem"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestFindOutput(t *testing.T) {
	type key = protorecord.Built[model_core_pb.TopLevelAnyView]
	type evaluatedKey struct {
		reference []byte
		message   protorecord.Built[model_evaluation_pb.EvaluationsView]
	}

	buildResult := model_core.NewTopLevelAny(
		(model_analysis_pb.BuildResult_KeyView{}).Type(),
		(&model_analysis_pb.BuildResult_KeyBuilder{}).SetQuery("@@a+//:all"),
	)
	newTargetCompletion := func(label string) key {
		return model_core.NewTopLevelAny(
			(model_analysis_pb.TargetCompletion_KeyView{}).Type(),
			(&model_analysis_pb.TargetCompletion_KeyBuilder{}).SetLabel(label),
		)
	}
	newFileRoot := func(label string, directoryLayout model_analysis_pb.DirectoryLayout) key {
		return model_core.NewTopLevelAny(
			(model_analysis_pb.FileRoot_KeyView{}).Type(),
			(&model_analysis_pb.FileRoot_KeyBuilder{}).
				SetFile((&model_starlark_pb.FileBuilder{}).SetLabel(label).Build()).
				SetDirectoryLayout(directoryLayout),
		)
	}
	newFileRootValue := func(filename string) []byte {
		return protorecord.ToView((&model_analysis_pb.FileRoot_ValueBuilder{}).
			SetRootDirectory(protorecord.BuildRepeatedMessage(
				(&model_filesystem_pb.DirectoryEntryBuilder{}).
					SetLeaf((&model_filesystem_pb.DirectoryLeafBuilder{}).
						SetNode((&model_filesystem_pb.DirectoryLeaf_NodeBuilder{}).
							SetName(filename).
							Build()).
						Build()).
					Build(),
			)).
			Build()).Raw()
	}
	newKeys := func(keys ...key) protorecord.Built[protorecord.RepeatedMessage[model_evaluation_pb.KeysView]] {
		leaves := make([]protorecord.Built[model_evaluation_pb.KeysView], 0, len(keys))
		for _, k := range keys {
			leaves = append(leaves, (&model_evaluation_pb.KeysBuilder{}).
				SetLeaf((&model_core_pb.AnyBuilder{}).SetValue(k).Build()).
				Build())
		}
		return protorecord.BuildRepeatedMessage(leaves...)
	}
	// Lists of evaluations are sorted by key reference.
	newEvaluations := func(evaluatedKeys []evaluatedKey) protorecord.Built[list_pb.ListView[model_evaluation_pb.EvaluationsView]] {
		slices.SortFunc(evaluatedKeys, func(a, b evaluatedKey) int { return bytes.Compare(a.reference, b.reference) })
		elements := make([]protorecord.Built[model_evaluation_pb.EvaluationsView], 0, len(evaluatedKeys))
		for _, evaluatedKey := range evaluatedKeys {
			elements = append(elements, evaluatedKey.message)
		}
		return (&list_pb.ListBuilder[model_evaluation_pb.EvaluationsView]{}).
			SetElements(protorecord.BuildRepeatedMessage(elements...)).
			Build()
	}
	newEvaluatedKey := func(k key, value []byte, dependencies []key, nested ...evaluatedKey) evaluatedKey {
		reference := util.Must(model_core.ComputeTopLevelMessageReference(
			model_core.NewSimpleTopLevelMessage[object.LocalReference](protorecord.ToView(k)),
			object.SHA256V1ReferenceFormat,
		)).GetRawReference()
		return evaluatedKey{
			reference: reference,
			message: (&model_evaluation_pb.EvaluationsBuilder{}).
				SetLeaf((&model_evaluation_pb.EvaluatedKeyBuilder{}).
					SetKeyReference(reference).
					SetGraphlet((&model_evaluation_pb.GraphletBuilder{}).
						SetEvaluation((&model_core_spill_pb.SpillableBuilder[model_evaluation_pb.GraphletView, model_evaluation_pb.EvaluationView]{}).
							SetInline((&model_evaluation_pb.EvaluationBuilder{}).
								SetValue((&model_core_pb.OpaqueBuilder{}).SetValue(value).Build()).
								SetDirectVariableDependencyKeys((&model_core_spill_pb.SpillableListBuilder[model_evaluation_pb.EvaluationView, model_evaluation_pb.KeysView]{}).
									SetInline((&list_pb.ListBuilder[model_evaluation_pb.KeysView]{}).
										SetElements(newKeys(dependencies...)).
										Build()).
									Build()).
								Build()).
							Build()).
						SetDependencyEvaluations((&model_core_spill_pb.SpillableListBuilder[model_evaluation_pb.GraphletView, model_evaluation_pb.EvaluationsView]{}).
							SetInline(newEvaluations(nested)).
							Build()).
						Build()).
					Build()).
				Build(),
		}
	}

	// The build yields three outputs. The evaluation of "hoisted" is
	// stored at the top level, while the others are nested in the
	// graphlets of the targets to which they belong. "input" is only
	// used to build "nested". There are two instances of "ambiguous".
	const inputRoot, runfiles = model_analysis_pb.DirectoryLayout_INPUT_ROOT, model_analysis_pb.DirectoryLayout_RUNFILES
	target1, target2 := newTargetCompletion("@@a+//:target1"), newTargetCompletion("@@a+//:target2")
	nested, hoisted, input := newFileRoot("@@a+//:nested", inputRoot), newFileRoot("@@a+//b:hoisted", inputRoot), newFileRoot("@@a+//:input", inputRoot)
	ambiguous1, ambiguous2 := newFileRoot("@@a+//:ambiguous", inputRoot), newFileRoot("@@a+//:ambiguous", runfiles)
	action := protorecord.ToView((&model_evaluation_pb.ActionBuilder{}).SetRequestedKeys(newKeys(buildResult)).Build())
	outcomes := protorecord.ToView(newEvaluations([]evaluatedKey{
		newEvaluatedKey(
			buildResult, nil, []key{target1, target2},
			newEvaluatedKey(
				target1, nil, []key{nested, hoisted},
				newEvaluatedKey(
					nested, newFileRootValue("nested"), []key{input},
					newEvaluatedKey(input, newFileRootValue("input"), nil),
				),
			),
			newEvaluatedKey(
				target2, nil, []key{hoisted, ambiguous1, ambiguous2},
				newEvaluatedKey(ambiguous1, newFileRootValue("ambiguous1"), nil),
				newEvaluatedKey(ambiguous2, newFileRootValue("ambiguous2"), nil),
			),
		),
		newEvaluatedKey(hoisted, newFileRootValue("hoisted"), nil),
	}))
	find := func(outputLabel string) (*builtOutput, error) {
		return findOutput(
			t.Context(),
			&graphanalysis.OutcomesReaders[object.LocalReference]{},
			object.SHA256V1ReferenceFormat,
			model_core.NewSimpleMessage[object.LocalReference](action.GetRequestedKeys()),
			model_core.NewSimpleMessage[object.LocalReference](outcomes.GetElements()),
			outputLabel,
		)
	}

	for outputLabel, expected := range map[string]struct{ filename, path string }{
		"@@a+//:nested":   {filename: "nested", path: "external/a+/nested"},
		"@@a+//b:hoisted": {filename: "hoisted", path: "external/a+/b/hoisted"},
	} {
		output, err := find(outputLabel)
		require.NoError(t, err)
		require.Equal(t, expected.path, output.path)
		require.Equal(t, 1, output.rootDirectory.Message.Len())
		require.Equal(t, expected.filename, output.rootDirectory.Message.At(0).GetLeaf().GetNode().GetName())
	}

	// Files that are only used as inputs of actions are not outputs.
	_, err := find("@@a+//:input")
	testutil.RequireEqualStatus(t, status.Error(codes.NotFound, "Build has no output \"@@a+//:input\". Available outputs: [@@a+//:ambiguous, @@a+//:nested, @@a+//b:hoisted]"), err)
	_, err = find("@@a+//:ambiguous")
	testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Build has 2 outputs \"@@a+//:ambiguous\", as it was built for multiple configurations"), err)
}
