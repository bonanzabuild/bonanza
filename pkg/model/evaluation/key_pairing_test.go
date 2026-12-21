package evaluation_test

import (
	"fmt"
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

func TestPairKeys(t *testing.T) {
	newKey := func(reference byte, erased model_evaluation.ErasedKeyReference, keyType string, features ...string) model_evaluation.PairableKey {
		return model_evaluation.PairableKey{
			KeyReference:       object.MustNewSHA256V1LocalReference(fmt.Sprintf("%064x", reference), 100, 0, 0, 0),
			ErasedKeyReference: erased,
			KeyType:            keyType,
			GetFeatures:        func() []string { return features },
		}
	}
	// Key for which there is only one way of pairing it, meaning that
	// its features should not be requested.
	newUnambiguousKey := func(reference byte, erased model_evaluation.ErasedKeyReference, keyType string) model_evaluation.PairableKey {
		key := newKey(reference, erased, keyType)
		key.GetFeatures = func() []string {
			t.Error("Features should not be requested")
			return nil
		}
		return key
	}

	t.Run("Empty", func(t *testing.T) {
		require.Empty(t, model_evaluation.PairKeys(nil, nil))
	})

	t.Run("Unambiguous", func(t *testing.T) {
		require.Equal(
			t,
			[]model_evaluation.KeyPair{{A: 0, B: 1}, {A: 1, B: 2}, {A: 2, B: 0}, {A: 3, B: -1}, {A: -1, B: 3}},
			model_evaluation.PairKeys(
				[]model_evaluation.PairableKey{
					newUnambiguousKey(1, 1, "Target"),
					newUnambiguousKey(2, 2, "Target"),
					newUnambiguousKey(3, 3, "Result"),
					newUnambiguousKey(4, 4, "Package"),
				},
				[]model_evaluation.PairableKey{
					// Only has the type in common.
					newUnambiguousKey(5, 5, "Result"),
					// Identical.
					newUnambiguousKey(1, 1, "Target"),
					// Refers to different objects.
					newUnambiguousKey(6, 2, "Target"),
					newUnambiguousKey(7, 7, "Glob"),
				},
			),
		)
	})

	t.Run("IdenticalKeysArePreferred", func(t *testing.T) {
		// The same target may be present using multiple
		// configurations, of which only one changes.
		require.Equal(
			t,
			[]model_evaluation.KeyPair{{A: 0, B: 1}, {A: 1, B: 0}},
			model_evaluation.PairKeys(
				[]model_evaluation.PairableKey{newUnambiguousKey(1, 1, "Target"), newUnambiguousKey(2, 1, "Target")},
				[]model_evaluation.PairableKey{newUnambiguousKey(3, 1, "Target"), newUnambiguousKey(1, 1, "Target")},
			),
		)
	})

	t.Run("SimilarConfigurations", func(t *testing.T) {
		// If all configurations of a target change, the ones that
		// resemble each other the most should be paired.
		require.Equal(
			t,
			[]model_evaluation.KeyPair{{A: 0, B: 1}, {A: 1, B: 0}, {A: -1, B: 2}},
			model_evaluation.PairKeys(
				[]model_evaluation.PairableKey{
					newKey(1, 1, "Target", "//:t", "mode=opt", "platform=target"),
					newKey(2, 1, "Target", "//:t", "mode=opt", "platform=exec"),
				},
				[]model_evaluation.PairableKey{
					newKey(3, 1, "Target", "//:t", "mode=dbg", "platform=exec"),
					newKey(4, 1, "Target", "//:t", "mode=dbg", "platform=target"),
					newKey(5, 1, "Target", "//:t", "mode=dbg", "platform=other"),
				},
			),
		)
	})

	t.Run("UnrelatedKeysOfSameType", func(t *testing.T) {
		// Features that all keys have in common should not cause
		// unrelated keys to be paired.
		require.Equal(
			t,
			[]model_evaluation.KeyPair{{A: 0, B: -1}, {A: 1, B: 1}, {A: -1, B: 0}},
			model_evaluation.PairKeys(
				[]model_evaluation.PairableKey{
					newKey(1, 1, "Select", "{", "}", "condition=a", "package=a"),
					newKey(2, 2, "Select", "{", "}", "condition=b", "package=b", "x"),
				},
				[]model_evaluation.PairableKey{
					newKey(3, 3, "Select", "{", "}", "condition=c", "package=c"),
					newKey(4, 4, "Select", "{", "}", "condition=b", "package=b", "y"),
				},
			),
		)
	})

	t.Run("TooManyKeys", func(t *testing.T) {
		// Comparing all keys would take too long. Only pair them
		// if it's known that they are closely related.
		newKeys := func(offset int, keyType string, getErased func(i int) int) []model_evaluation.PairableKey {
			keys := make([]model_evaluation.PairableKey, 0, 300)
			for i := range 300 {
				key := newUnambiguousKey(0, model_evaluation.ErasedKeyReference(getErased(offset+i)), keyType)
				key.KeyReference = object.MustNewSHA256V1LocalReference(fmt.Sprintf("%064x", offset+i), 100, 0, 0, 0)
				keys = append(keys, key)
			}
			return keys
		}
		same := func(i int) int { return 0 }
		pairs := model_evaluation.PairKeys(newKeys(1, "Target", same), newKeys(1001, "Target", same))
		require.Len(t, pairs, 300)
		require.Equal(t, model_evaluation.KeyPair{A: 299, B: 299}, pairs[299])

		different := func(i int) int { return i }
		pairs = model_evaluation.PairKeys(newKeys(1, "Target", different), newKeys(1001, "Target", different))
		require.Len(t, pairs, 600)
	})
}
