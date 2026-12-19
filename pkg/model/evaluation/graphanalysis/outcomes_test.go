package graphanalysis_test

import (
	"context"
	"encoding/binary"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_core_spill_pb "bonanza.build/pkg/proto/model/core/spill"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestReadOutcomes(t *testing.T) {
	ctx := context.Background()
	referenceFormat := object.SHA256V1ReferenceFormat

	// Keys are messages of an arbitrary type.
	newKey := func(n uint64) protorecord.Built[model_core_pb.TopLevelAnyView] {
		return model_core.NewTopLevelAny(
			(model_evaluation_pb.ProgressCounterView{}).Type(),
			(&model_evaluation_pb.ProgressCounterBuilder{}).SetCurrent(n),
		)
	}
	getKeyReference := func(n uint64) []byte {
		return util.Must(model_core.ComputeTopLevelMessageReference(
			model_core.NewSimpleTopLevelMessage[object.LocalReference](protorecord.ToView(newKey(n))),
			referenceFormat,
		)).GetRawReference()
	}
	getKey := func(n uint64) graphanalysis.Key {
		return graphanalysis.Key(binary.LittleEndian.Uint64(getKeyReference(n)))
	}
	newKeys := func(ns ...uint64) protorecord.Built[protorecord.RepeatedMessage[model_evaluation_pb.KeysView]] {
		keys := make([]protorecord.Built[model_evaluation_pb.KeysView], 0, len(ns))
		for _, n := range ns {
			keys = append(keys, (&model_evaluation_pb.KeysBuilder{}).
				SetLeaf((&model_core_pb.AnyBuilder{}).SetValue(newKey(n)).Build()).
				Build())
		}
		return protorecord.BuildRepeatedMessage(keys...)
	}
	const failed = "failed"
	newEvaluatedKey := func(n uint64, value string, dependencies []uint64, nested ...protorecord.Built[model_evaluation_pb.EvaluationsView]) protorecord.Built[model_evaluation_pb.EvaluationsView] {
		evaluation := &model_evaluation_pb.EvaluationBuilder{}
		if value != failed {
			evaluation.SetValue((&model_core_pb.OpaqueBuilder{}).SetValue([]byte(value)).Build())
		}
		if len(dependencies) > 0 {
			evaluation.SetDirectVariableDependencyKeys(
				(&model_core_spill_pb.SpillableListBuilder[model_evaluation_pb.EvaluationView, model_evaluation_pb.KeysView]{}).
					SetInline((&list_pb.ListBuilder[model_evaluation_pb.KeysView]{}).
						SetElements(newKeys(dependencies...)).
						Build()).
					Build(),
			)
		}
		graphlet := (&model_evaluation_pb.GraphletBuilder{}).
			SetEvaluation((&model_core_spill_pb.SpillableBuilder[model_evaluation_pb.GraphletView, model_evaluation_pb.EvaluationView]{}).
				SetInline(evaluation.Build()).
				Build())
		if len(nested) > 0 {
			graphlet.SetDependencyEvaluations(
				(&model_core_spill_pb.SpillableListBuilder[model_evaluation_pb.GraphletView, model_evaluation_pb.EvaluationsView]{}).
					SetInline((&list_pb.ListBuilder[model_evaluation_pb.EvaluationsView]{}).
						SetElements(protorecord.BuildRepeatedMessage(nested...)).
						Build()).
					Build(),
			)
		}
		return (&model_evaluation_pb.EvaluationsBuilder{}).
			SetLeaf((&model_evaluation_pb.EvaluatedKeyBuilder{}).
				SetKeyReference(getKeyReference(n)).
				SetGraphlet(graphlet.Build()).
				Build()).
			Build()
	}

	// Reads the outcomes of a build for which key 1 was requested.
	action := protorecord.ToView((&model_evaluation_pb.ActionBuilder{}).SetRequestedKeys(newKeys(1)).Build())
	readOutcomes := func(evaluations ...protorecord.Built[model_evaluation_pb.EvaluationsView]) (*graphanalysis.Outcomes, error) {
		outcomesList := protorecord.ToView(
			(&list_pb.ListBuilder[model_evaluation_pb.EvaluationsView]{}).
				SetElements(protorecord.BuildRepeatedMessage(evaluations...)).
				Build(),
		)
		return graphanalysis.ReadOutcomes(
			ctx,
			&graphanalysis.OutcomesReaders[object.LocalReference]{},
			referenceFormat,
			model_core.NewSimpleMessage[object.LocalReference](action.GetRequestedKeys()),
			model_core.NewSimpleMessage[object.LocalReference](outcomesList.GetElements()),
		)
	}

	// Key 1 depends on keys 2 and 3. Key 2 is nested into the
	// graphlet of key 1, and has key 4 nested into it. Key 3 is
	// stored at the top level, and depends on key 5. Keys 3 and 4
	// have the same value. Key 2 is also stored at the top level,
	// having a different value. As it was already encountered, that
	// copy should be ignored. The value of key 5 is an empty message.
	outcomes, err := readOutcomes(
		newEvaluatedKey(
			1, "one", []uint64{2, 3},
			newEvaluatedKey(
				2, "two", []uint64{4},
				newEvaluatedKey(4, "same", nil),
			),
		),
		newEvaluatedKey(3, "same", []uint64{5}),
		newEvaluatedKey(5, "", nil),
		newEvaluatedKey(2, "other", nil),
	)
	require.NoError(t, err)

	require.Len(t, outcomes.Keys, 5)
	require.Equal(t, []graphanalysis.Key{getKey(2), getKey(3)}, outcomes.Keys[getKey(1)].Dependencies)
	require.Equal(t, []graphanalysis.Key{getKey(4)}, outcomes.Keys[getKey(2)].Dependencies)
	require.Equal(t, []graphanalysis.Key{getKey(5)}, outcomes.Keys[getKey(3)].Dependencies)
	require.Empty(t, outcomes.Keys[getKey(4)].Dependencies)
	require.Empty(t, outcomes.Keys[getKey(5)].Dependencies)

	// Keys should belong to the equivalence class of their type,
	// including the one that was requested. As none of them contain
	// any links, erasing these should have no effect.
	require.Equal(t, []graphanalysis.Key{getKey(1)}, outcomes.GetRoots())
	require.Equal(t, []model_evaluation_pb.KeyReferenceType{
		model_evaluation_pb.KeyReferenceType_KEY,
		model_evaluation_pb.KeyReferenceType_ERASED_KEY,
		model_evaluation_pb.KeyReferenceType_KEY_TYPE,
	}, outcomes.KeyReferenceTypes)
	keyTypeReference := util.Must(model_evaluation.NewKeyTypeReference(protorecord.ToView((model_evaluation_pb.ProgressCounterView{}).Type()), referenceFormat))
	for n := uint64(1); n <= 5; n++ {
		require.Equal(t, []uint64{uint64(getKey(n)), uint64(getKey(n)), uint64(keyTypeReference)}, outcomes.Keys[getKey(n)].KeyReferences)
	}

	for n, value := range map[uint64]string{1: "one", 2: "two", 3: "same", 4: "same"} {
		valueReference := util.Must(object.NewLocalReferenceFromData(
			referenceFormat,
			object.OutgoingReferencesList[object.LocalReference]{},
			[]byte(value),
		))
		require.Equal(t, binary.LittleEndian.Uint64(valueReference.GetRawReference()), outcomes.Keys[getKey(n)].ValueReference)
	}
	require.Zero(t, outcomes.Keys[getKey(5)].ValueReference)

	// If a build fails, only keys that were evaluated successfully
	// should be returned.
	outcomes, err = readOutcomes(
		newEvaluatedKey(1, failed, []uint64{2, 3}),
		newEvaluatedKey(2, "two", []uint64{4}),
		newEvaluatedKey(3, failed, nil),
		newEvaluatedKey(4, "four", nil),
	)
	require.NoError(t, err)
	require.Len(t, outcomes.Keys, 2)
	require.Equal(t, []graphanalysis.Key{getKey(4)}, outcomes.Keys[getKey(2)].Dependencies)
	require.Contains(t, outcomes.Keys, getKey(4))
	require.Equal(t, []graphanalysis.Key{getKey(2)}, outcomes.GetRoots())

	// Keys that were evaluated successfully can't depend on ones
	// that were not.
	_, err = readOutcomes(newEvaluatedKey(1, "one", []uint64{2}))
	testutil.RequireEqualStatus(
		t,
		status.Errorf(codes.InvalidArgument, "Key %016x depends on key %016x, for which no outcome is available", uint64(getKey(1)), uint64(getKey(2))),
		err,
	)

	// The message of a key can't be obtained if it was not
	// requested, nor is a dependency of another key.
	_, err = readOutcomes(newEvaluatedKey(2, "two", nil))
	testutil.RequireEqualStatus(
		t,
		status.Errorf(codes.InvalidArgument, "Key %016x was not requested, nor does any other key depend on it, which may be because the requested keys belong to a different evaluation", uint64(getKey(2))),
		err,
	)
}

func TestReadOutcomesKeysContainingLinks(t *testing.T) {
	// Keys that only differ in the objects they reference should
	// have all equivalence classes in common, except for the first.
	ctx := t.Context()
	referenceFormat := object.SHA256V1ReferenceFormat
	getKeyReferences := func(hash string) []uint64 {
		// Key containing a single link.
		key, _ := model_core.SortAndSetReferences(model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata]) protorecord.Built[model_core_pb.TopLevelAnyView] {
			return model_core.NewTopLevelAny(
				(model_core_pb.DecodableReferenceView{}).Type(),
				patcher.AddDecodableReference(util.Must(model_core.NewDecodable(
					model_core.MetadataEntry[model_core.NoopReferenceMetadata]{
						LocalReference: object.MustNewSHA256V1LocalReference(hash, 100, 0, 0, 0),
					},
					[]byte(hash[:16]),
				))),
			)
		}))
		keyReference := util.Must(model_core.ComputeTopLevelMessageReference(key, referenceFormat))

		action, _ := model_core.SortAndSetReferences(model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata]) protorecord.Built[model_evaluation_pb.ActionView] {
			return (&model_evaluation_pb.ActionBuilder{}).
				SetRequestedKeys(protorecord.BuildRepeatedMessage((&model_evaluation_pb.KeysBuilder{}).
					SetLeaf(model_core.EmbedTopLevelAny(patcher, model_core.NewDiscardingObjectCapturer[object.LocalReference](), key).Build()).
					Build())).
				Build()
		}))
		outcomesList := protorecord.ToView(
			(&list_pb.ListBuilder[model_evaluation_pb.EvaluationsView]{}).
				SetElements(protorecord.BuildRepeatedMessage((&model_evaluation_pb.EvaluationsBuilder{}).
					SetLeaf((&model_evaluation_pb.EvaluatedKeyBuilder{}).
						SetKeyReference(keyReference.GetRawReference()).
						SetGraphlet((&model_evaluation_pb.GraphletBuilder{}).
							SetEvaluation((&model_core_spill_pb.SpillableBuilder[model_evaluation_pb.GraphletView, model_evaluation_pb.EvaluationView]{}).
								SetInline((&model_evaluation_pb.EvaluationBuilder{}).
									SetValue((&model_core_pb.OpaqueBuilder{}).SetValue([]byte("value")).Build()).
									Build()).
								Build()).
							Build()).
						Build()).
					Build())).
				Build(),
		)
		outcomes, err := graphanalysis.ReadOutcomes(
			ctx,
			&graphanalysis.OutcomesReaders[object.LocalReference]{},
			referenceFormat,
			model_core.Nested(action.Decay(), action.Message.GetRequestedKeys()),
			model_core.NewSimpleMessage[object.LocalReference](outcomesList.GetElements()),
		)
		require.NoError(t, err)
		require.Len(t, outcomes.Keys, 1)
		keyReferences := outcomes.Keys[graphanalysis.Key(binary.LittleEndian.Uint64(keyReference.GetRawReference()))].KeyReferences
		require.Len(t, keyReferences, 3)
		return keyReferences
	}

	keyReferences1 := getKeyReferences("185e3ff1d1d2c9fd0a5b27bf4c9fe3f3a1f5f4f2f1a4d8c2b6e0a9d7c5b3a191")
	keyReferences2 := getKeyReferences("7ab6e0c1d7a9e5b9f9d0c8a3e2b1f4d6c5a7988b6e4d3c2f1a0b9c8d7e6f5a4b")
	require.NotEqual(t, keyReferences1[0], keyReferences2[0])
	require.NotEqual(t, keyReferences1[0], keyReferences1[1])
	require.Equal(t, keyReferences1[1:], keyReferences2[1:])
}

func TestOutcomesGetRoots(t *testing.T) {
	getRoots := func(dependencies map[graphanalysis.Key][]graphanalysis.Key) []graphanalysis.Key {
		outcomes := graphanalysis.Outcomes{Keys: map[graphanalysis.Key]graphanalysis.Outcome{}}
		for key, d := range dependencies {
			outcomes.Keys[key] = graphanalysis.Outcome{Dependencies: d}
		}
		return outcomes.GetRoots()
	}

	require.Empty(t, getRoots(nil))
	require.Equal(
		t,
		[]graphanalysis.Key{1, 5},
		getRoots(map[graphanalysis.Key][]graphanalysis.Key{5: {2, 3}, 2: {3}, 3: nil, 1: {3}}),
	)

	// Cycles, which may be caused by keys whose references collide.
	require.Empty(t, getRoots(map[graphanalysis.Key][]graphanalysis.Key{1: {2}, 2: {1}}))
}
