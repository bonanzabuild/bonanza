package evaluation_test

import (
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestNewFrontier(t *testing.T) {
	t.Run("Empty", func(t *testing.T) {
		// Without any key types, no frontier is used, so that
		// tag keys remain unchanged.
		frontier, err := model_evaluation.NewFrontier(nil)
		require.NoError(t, err)
		require.Nil(t, frontier)

		frontier, err = model_evaluation.NewFrontier([]model_evaluation.FrontierTier{{Name: "empty"}})
		require.NoError(t, err)
		require.Nil(t, frontier)
		require.Nil(t, frontier.GetFrontierKeyTypesHash())
	})

	t.Run("Hash", func(t *testing.T) {
		// The hash only depends on the set of key types, not
		// on how they are grouped into tiers or ordered.
		frontier1, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "lower", KeyTypes: []string{"a.A", "a.B"}},
			{Name: "upper", KeyTypes: []string{"a.C"}},
		})
		require.NoError(t, err)
		frontier2, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "all", KeyTypes: []string{"a.C", "a.B", "a.A"}},
		})
		require.NoError(t, err)
		require.Len(t, frontier1.GetFrontierKeyTypesHash(), 32)
		require.Equal(t, frontier1.GetFrontierKeyTypesHash(), frontier2.GetFrontierKeyTypesHash())

		frontier3, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "all", KeyTypes: []string{"a.A", "a.B"}},
		})
		require.NoError(t, err)
		require.NotEqual(t, frontier1.GetFrontierKeyTypesHash(), frontier3.GetFrontierKeyTypesHash())
	})

	t.Run("DuplicateKeyType", func(t *testing.T) {
		_, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "lower", KeyTypes: []string{"a.A"}},
			{Name: "upper", KeyTypes: []string{"a.A"}},
		})
		require.EqualError(t, err, "key type a.A is part of multiple tiers")
	})

	t.Run("DuplicateTierName", func(t *testing.T) {
		_, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "tier", KeyTypes: []string{"a.A"}},
			{Name: "tier", KeyTypes: []string{"a.B"}},
		})
		require.EqualError(t, err, "multiple tiers are named \"tier\"")
	})

	t.Run("UnknownStopSetTier", func(t *testing.T) {
		_, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "upper", KeyTypes: []string{"a.A"}, DeepStopSets: [][]string{{"lower"}}},
		})
		require.EqualError(t, err, "invalid stop set of tier \"upper\": unknown tier \"lower\"")
	})

	t.Run("StopSetsNotCoarseToFine", func(t *testing.T) {
		// Each stop set must contain the previous one.
		_, err := model_evaluation.NewFrontier([]model_evaluation.FrontierTier{
			{Name: "lower", KeyTypes: []string{"a.A"}},
			{Name: "middle", KeyTypes: []string{"a.B"}},
			{Name: "upper", KeyTypes: []string{"a.C"}, DeepStopSets: [][]string{{"lower", "middle"}, {"lower"}}},
		})
		require.EqualError(t, err, "stop sets of tier \"upper\" are not ordered from coarse to fine")
	})
}
