package graphanalysis_test

import (
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestBuildReplayer(t *testing.T) {
	newOutcomes := func(keys map[graphanalysis.Key]graphanalysis.Outcome) *graphanalysis.Outcomes {
		for key, outcome := range keys {
			outcome.KeyReferences = []uint64{uint64(key), 1000 + uint64(key)}
			keys[key] = outcome
		}
		return &graphanalysis.Outcomes{
			KeyReferenceTypes: []model_evaluation_pb.KeyReferenceType{
				model_evaluation_pb.KeyReferenceType_KEY,
				model_evaluation_pb.KeyReferenceType_ERASED_KEY,
			},
			Keys: keys,
		}
	}
	newOutcome := func(value uint64, dependencies ...graphanalysis.Key) graphanalysis.Outcome {
		return graphanalysis.Outcome{
			ValueReference: value,
			Dependencies:   dependencies,
		}
	}

	// Key 1 is an input. Key 5 is requested, and is at the end of a
	// chain of keys that all transitively depend on it.
	oldOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
		1: newOutcome(100),
		2: newOutcome(200, 1),
		3: newOutcome(300, 2),
		4: newOutcome(400, 3),
		5: newOutcome(500, 4),
	})
	nestAll := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(nil))
	hoistKey2 := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
		model_evaluation_pb.KeyReferenceType_ERASED_KEY: {1002},
	}))
	hoistAll := graphanalysis.NewBuildReplayer(oldOutcomes, model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
		model_evaluation_pb.KeyReferenceType_KEY: {2, 3, 4, 5},
	}))

	t.Run("NoChanges", func(t *testing.T) {
		// Every key that is hoisted needs to be looked up.
		require.Equal(t, 1, nestAll.CountLookups(oldOutcomes))
		require.Equal(t, 2, hoistKey2.CountLookups(oldOutcomes))
		require.Equal(t, 4, hoistAll.CountLookups(oldOutcomes))
	})

	t.Run("AbsorbedChange", func(t *testing.T) {
		// Key 2 absorbs the change to the input. If it is
		// nested, none of the graphlets can be reused.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(200, 1),
			3: newOutcome(300, 2),
			4: newOutcome(400, 3),
			5: newOutcome(500, 4),
		})
		require.Equal(t, 4, nestAll.CountLookups(newOutcomes))
		require.Equal(t, 2, hoistKey2.CountLookups(newOutcomes))
		require.Equal(t, 4, hoistAll.CountLookups(newOutcomes))
	})

	t.Run("RemovedKeys", func(t *testing.T) {
		// Key 5 no longer depends on keys 3 and 4. This can only
		// be discovered after observing that these changed.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			2: newOutcome(201, 1),
			5: newOutcome(501, 2),
		})
		require.Equal(t, 4, nestAll.CountLookups(newOutcomes))
		require.Equal(t, 4, hoistAll.CountLookups(newOutcomes))
	})

	t.Run("AddedKeys", func(t *testing.T) {
		// Key 7 was requested, while it was not part of the old
		// build. The graphlet of key 4 can be reused.
		newOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1),
			3: newOutcome(300, 2),
			4: newOutcome(400, 3),
			6: newOutcome(600, 1),
			7: newOutcome(700, 4, 6),
		})
		require.Equal(t, 3, nestAll.CountLookups(newOutcomes))
	})

	t.Run("Cycle", func(t *testing.T) {
		// Collisions may cause graphs to contain cycles. These
		// should not cause replaying to hang.
		cyclicOutcomes := newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(100),
			2: newOutcome(200, 1, 3),
			3: newOutcome(300, 2),
			4: newOutcome(400, 3),
		})
		replayer := graphanalysis.NewBuildReplayer(cyclicOutcomes, model_evaluation.NewHoistedKeys(nil))
		// The cycle is broken by assuming that key 2 is hoisted.
		require.Equal(t, 2, replayer.CountLookups(cyclicOutcomes))
		// Keys 2 and 3 are no longer present.
		require.Equal(t, 3, replayer.CountLookups(newOutcomes(map[graphanalysis.Key]graphanalysis.Outcome{
			1: newOutcome(101),
			4: newOutcome(401, 1),
		})))
	})
}
