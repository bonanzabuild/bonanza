package graphanalysis_test

import (
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/model/evaluation/graphanalysis"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestHoistedKeysTrainer(t *testing.T) {
	ctx := t.Context()
	keyReferenceTypes := []model_evaluation_pb.KeyReferenceType{
		model_evaluation_pb.KeyReferenceType_KEY,
		model_evaluation_pb.KeyReferenceType_ERASED_KEY,
		model_evaluation_pb.KeyReferenceType_KEY_TYPE,
	}
	newOutcomes := func(outcomes ...graphanalysis.Outcome) *graphanalysis.Outcomes {
		keys := map[graphanalysis.Key]graphanalysis.Outcome{}
		for _, outcome := range outcomes {
			keys[graphanalysis.Key(outcome.KeyReferences[0])] = outcome
		}
		return &graphanalysis.Outcomes{
			KeyReferenceTypes: keyReferenceTypes,
			Keys:              keys,
		}
	}
	newOutcome := func(key, erasedKey, keyType, value uint64, dependencies ...graphanalysis.Key) graphanalysis.Outcome {
		return graphanalysis.Outcome{
			KeyReferences:  []uint64{key, erasedKey, keyType},
			ValueReference: value,
			Dependencies:   dependencies,
		}
	}
	newErasedKeys := func(references ...uint64) *model_evaluation.HoistedKeys {
		return model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
			model_evaluation_pb.KeyReferenceType_ERASED_KEY: references,
		})
	}
	train := func(t *testing.T, maximumHoistedKeysCount int, builds ...*graphanalysis.Outcomes) *model_evaluation.HoistedKeys {
		trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, &graphanalysis.CachePolicy{})
		for _, build := range builds {
			require.NoError(t, trainer.Observe(build))
		}
		hoistedKeys, err := trainer.GetHoistedKeys(ctx, maximumHoistedKeysCount)
		require.NoError(t, err)
		return hoistedKeys
	}

	t.Run("InsufficientBuilds", func(t *testing.T) {
		trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, &graphanalysis.CachePolicy{})
		expectedErr := status.Error(codes.InvalidArgument, "The outcomes of at least two builds need to be observed")
		_, err := trainer.GetHoistedKeys(ctx, 1000)
		testutil.RequireEqualStatus(t, expectedErr, err)
		require.NoError(t, trainer.Observe(newOutcomes()))
		_, err = trainer.GetHoistedKeys(ctx, 1000)
		testutil.RequireEqualStatus(t, expectedErr, err)
	})

	t.Run("KeyReferenceTypes", func(t *testing.T) {
		trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, &graphanalysis.CachePolicy{})
		withoutErasedKey := &graphanalysis.Outcomes{
			KeyReferenceTypes: []model_evaluation_pb.KeyReferenceType{
				model_evaluation_pb.KeyReferenceType_KEY,
				model_evaluation_pb.KeyReferenceType_KEY_TYPE,
			},
		}
		testutil.RequireEqualStatus(
			t,
			status.Error(codes.InvalidArgument, "Outcomes do not contain key references of type ERASED_KEY"),
			trainer.Observe(withoutErasedKey),
		)
		require.NoError(t, trainer.Observe(newOutcomes()))
		testutil.RequireEqualStatus(
			t,
			status.Error(codes.InvalidArgument, "Outcomes contain key references of types [KEY KEY_TYPE], while those of preceding builds contain types [KEY ERASED_KEY KEY_TYPE]"),
			trainer.Observe(withoutErasedKey),
		)
	})

	t.Run("MissingOutcome", func(t *testing.T) {
		trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, &graphanalysis.CachePolicy{})
		build := newOutcomes(newOutcome(2, 12, 100, 200, 1))
		require.NoError(t, trainer.Observe(build))
		require.NoError(t, trainer.Observe(build))
		_, err := trainer.GetHoistedKeys(ctx, 1000)
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Key 0000000000000002 depends on key 0000000000000001, for which no outcome is available"), err)
	})

	// Key 1 is an input that keys 2 and 3 depend on. Key 2 always
	// changes when the input does, while key 3 absorbs the change.
	// Key 4 depends on both, and is requested together with key 5,
	// which absorbs changes to key 2. No keys depend on key 5. Key 6
	// depends on key 3, and is thus unaffected.
	newBuild := func(version uint64) *graphanalysis.Outcomes {
		return newOutcomes(
			newOutcome(1, 11, 100, 1000+version),
			newOutcome(2, 12, 101, 2000+version, 1),
			newOutcome(3, 13, 102, 3000, 1),
			newOutcome(4, 14, 103, 4000+version, 2, 3, 6),
			newOutcome(5, 15, 104, 5000, 2),
			newOutcome(6, 16, 105, 6000, 3),
		)
	}

	t.Run("NoChanges", func(t *testing.T) {
		require.Equal(t, newErasedKeys(), train(t, 1000, newBuild(0), newBuild(0)))
	})

	t.Run("Absorber", func(t *testing.T) {
		// Only key 3 should be hoisted. Even though key 5 absorbs
		// changes as well, it can't be nested inside another key.
		require.Equal(t, newErasedKeys(13), train(t, 1000, newBuild(0), newBuild(1)))
		require.Equal(t, newErasedKeys(), train(t, 0, newBuild(0), newBuild(1)))
	})

	t.Run("Replay", func(t *testing.T) {
		trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, &graphanalysis.CachePolicy{})
		require.NoError(t, trainer.Observe(newBuild(0)))
		_, err := trainer.Replay(ctx, newBuild(1), 1000)
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "The outcomes of at least two builds need to be observed"), err)

		// If key 3 is hoisted, key 6 does not need to be looked
		// up separately. It is still needed to execute key 4,
		// meaning that this does not reduce the number of
		// lookups. If nothing changes, hoisting key 3 comes at
		// the cost of an additional lookup.
		require.NoError(t, trainer.Observe(newBuild(1)))
		replay, err := trainer.Replay(ctx, newBuild(2), 1000)
		require.NoError(t, err)
		require.Equal(t, graphanalysis.Replay{
			LookupsCount:          5,
			UnchangedLookupsCount: 4,
			MinimumLookupsCount:   5,
			ValuesWrittenCount:    4,
			GraphletsWrittenCount: 4,
		}, replay)
		replay, err = trainer.Replay(ctx, newBuild(2), 0)
		require.NoError(t, err)
		require.Equal(t, graphanalysis.Replay{
			LookupsCount:          5,
			UnchangedLookupsCount: 3,
			MinimumLookupsCount:   5,
			ValuesWrittenCount:    4,
			GraphletsWrittenCount: 4,
		}, replay)
	})

	t.Run("ReplayMinimumCachedGraphletHeight", func(t *testing.T) {
		// Key 5 is requested and nests keys 4 and 9, which each
		// nest two keys depending on an input. Key 7 absorbs a
		// change to input 11. The graphlet of key 5 can't be
		// reused, but its value can, which requires the values of
		// keys 4 and 9.
		newBuild := func(version uint64) *graphanalysis.Outcomes {
			return newOutcomes(
				newOutcome(1, 21, 100, 1000),
				newOutcome(2, 22, 101, 2000, 1),
				newOutcome(3, 23, 101, 3000, 6),
				newOutcome(4, 24, 102, 4000, 2, 3),
				newOutcome(5, 25, 103, 5000, 4, 9),
				newOutcome(6, 26, 100, 6000),
				newOutcome(7, 27, 101, 7000, 11),
				newOutcome(8, 28, 101, 8000, 12),
				newOutcome(9, 29, 102, 9000, 7, 8),
				newOutcome(11, 31, 100, 11000+version),
				newOutcome(12, 32, 100, 12000),
			)
		}
		replay := func(t *testing.T, cachePolicy *graphanalysis.CachePolicy) graphanalysis.Replay {
			trainer := graphanalysis.NewHoistedKeysTrainer(model_evaluation_pb.KeyReferenceType_ERASED_KEY, cachePolicy)
			require.NoError(t, trainer.Observe(newBuild(0)))
			require.NoError(t, trainer.Observe(newBuild(0)))
			replay, err := trainer.Replay(ctx, newBuild(1), 0)
			require.NoError(t, err)
			return replay
		}

		// If all graphlets are written, the graphlet of key 4 can
		// be reused, and so can the one of key 8 once key 9 is
		// looked up by value.
		require.Equal(t, graphanalysis.Replay{
			LookupsCount:          5,
			UnchangedLookupsCount: 1,
			MinimumLookupsCount:   2,
			ValuesWrittenCount:    1,
			GraphletsWrittenCount: 3,
		}, replay(t, &graphanalysis.CachePolicy{}))

		// If only the graphlet of key 5 is written, keys 4 and 9
		// need to be looked up by value, requiring the values of
		// all keys below them.
		require.Equal(t, graphanalysis.Replay{
			LookupsCount:          7,
			UnchangedLookupsCount: 1,
			MinimumLookupsCount:   2,
			ValuesWrittenCount:    1,
			GraphletsWrittenCount: 1,
		}, replay(t, &graphanalysis.CachePolicy{MinimumCachedGraphletHeight: 2}))
	})

	t.Run("RemovedKey", func(t *testing.T) {
		// Keys that are not part of the last build should not be
		// returned.
		require.Equal(t, newErasedKeys(), train(t, 1000, newBuild(0), newBuild(1), newOutcomes()))
	})

	t.Run("Class", func(t *testing.T) {
		// Key 23 is different from key 3, but belongs to the same
		// class. Observations of key 3 should apply to it.
		lastBuild := newOutcomes(
			newOutcome(1, 11, 100, 1002),
			newOutcome(23, 13, 102, 3000, 1),
			newOutcome(24, 24, 103, 4002, 23),
		)
		require.Equal(t, newErasedKeys(13), train(t, 1000, newBuild(0), newBuild(1), lastBuild))
	})

	t.Run("Cycle", func(t *testing.T) {
		// Collisions may cause graphs to contain cycles. These
		// should not cause training to hang.
		newCyclicBuild := func(version uint64) *graphanalysis.Outcomes {
			return newOutcomes(
				newOutcome(1, 11, 100, 1000+version),
				newOutcome(2, 12, 101, 2000, 1, 3),
				newOutcome(3, 13, 102, 3000, 2),
			)
		}
		require.Equal(t, newErasedKeys(12), train(t, 1000, newCyclicBuild(0), newCyclicBuild(1)))
	})

	t.Run("SharedDependents", func(t *testing.T) {
		// Keys 3 to 6 absorb changes to key 1, but all of them
		// need to be hoisted to be able to reuse keys 7 and 8.
		// They thus save half a lookup each. Key 9 absorbs changes
		// to key 2, and is the only one needed to reuse key 10.
		newBuild := func(version1, version2 uint64) *graphanalysis.Outcomes {
			return newOutcomes(
				newOutcome(1, 11, 100, 1000+version1),
				newOutcome(2, 12, 100, 2000+version2),
				newOutcome(3, 13, 101, 3000, 1),
				newOutcome(4, 14, 101, 4000, 1),
				newOutcome(5, 15, 101, 5000, 1),
				newOutcome(6, 16, 101, 6000, 1),
				newOutcome(7, 17, 102, 7000, 3, 4, 5, 6),
				newOutcome(8, 18, 102, 8000, 7),
				newOutcome(9, 19, 101, 9000, 2),
				newOutcome(10, 20, 102, 10000, 9),
			)
		}
		require.Equal(t, newErasedKeys(13, 14, 15, 16), train(t, 1000, newBuild(0, 0), newBuild(1, 0)))
		require.Equal(t, newErasedKeys(13, 14, 15, 16, 19), train(t, 1000, newBuild(0, 0), newBuild(1, 1)))

		// If changes to both happen during separate builds, only
		// key 9 saves sufficient lookups.
		require.Equal(t, newErasedKeys(19), train(t, 1000, newBuild(0, 0), newBuild(1, 0), newBuild(1, 1)))
	})

	t.Run("MaximumHoistedKeysCount", func(t *testing.T) {
		// Key 2 absorbs two changes, while having a single
		// dependent. Key 3 absorbs one change, and has three. Keys
		// 4 and 5 belong to the same class and both absorb one
		// change, having two dependents in total. Key 3 thus saves
		// 1.5 lookups per build, key 2 saves 1, and keys 4 and 5
		// save 0.5 each.
		newBuild := func(version1, version2 uint64) *graphanalysis.Outcomes {
			return newOutcomes(
				newOutcome(1, 11, 100, 1000+version1),
				newOutcome(2, 12, 101, 2000, 1),
				newOutcome(6, 16, 102, 6000, 2),
				newOutcome(10, 20, 100, 10000+version2),
				newOutcome(3, 13, 101, 3000, 10),
				newOutcome(7, 17, 102, 7000, 3),
				newOutcome(8, 18, 102, 8000, 3),
				newOutcome(22, 32, 102, 22000, 3),
				newOutcome(4, 14, 101, 4000, 10),
				newOutcome(5, 14, 101, 5000, 10),
				newOutcome(9, 19, 102, 9000, 4),
				newOutcome(21, 31, 102, 21000, 5),
			)
		}
		for maximumHoistedKeysCount, expected := range [][]uint64{
			{},
			{13},
			{12, 13},
			// The limit applies to keys. As the last class
			// contains two, it doesn't fit.
			{12, 13},
			{12, 13, 14},
			{12, 13, 14},
		} {
			require.Equal(
				t,
				newErasedKeys(expected...),
				train(t, maximumHoistedKeysCount, newBuild(0, 0), newBuild(1, 0), newBuild(2, 1)),
			)
		}
	})

	t.Run("Predicted", func(t *testing.T) {
		// Key 2 changes every time. Keys 3 and 4 depend on it.
		// During the first build key 2 did not exist, meaning
		// there are no observations of keys 3 and 4. Key 3 has the
		// same type as key 6, which is known to absorb changes.
		// Key 4 has the same type as key 2. Only key 3 should be
		// hoisted, as long as it has sufficient dependents.
		newBuild := func(version uint64, dependentsCount int, withPredicted bool) *graphanalysis.Outcomes {
			outcomes := []graphanalysis.Outcome{
				newOutcome(1, 11, 100, 1000+version),
				newOutcome(2, 12, 101, 2000+version, 1),
				newOutcome(6, 16, 102, 6000, 1),
			}
			if withPredicted {
				outcomes = append(
					outcomes,
					newOutcome(3, 13, 102, 3000, 2),
					newOutcome(4, 14, 101, 4000, 2),
				)
				for i := range uint64(dependentsCount) {
					outcomes = append(outcomes, newOutcome(1000+i, 10000+i, 103, 5000, 3, 4))
				}
			}
			return newOutcomes(outcomes...)
		}
		require.Equal(t, newErasedKeys(13), train(t, 1000, newBuild(0, 0, false), newBuild(1, 100, true)))
		require.Equal(t, newErasedKeys(), train(t, 1000, newBuild(0, 0, false), newBuild(1, 99, true)))
	})
}
