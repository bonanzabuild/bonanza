package analysis_test

import (
	"testing"

	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRepoStrategy(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newBuildSpecificationValue := func(defaultRepoPlatformName string) model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree] {
		return newBuilderView[model_analysis_pb.BuildSpecification_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.BuildSpecification_ValueBuilder {
			return (&model_analysis_pb.BuildSpecification_ValueBuilder{}).
				SetDefaultRepoPlatformName(defaultRepoPlatformName)
		})
	}
	compute := func(buildSpecification model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree]) (model_analysis.PatchedRepoStrategyValue[model_core.CreatedObjectTree], error) {
		e := NewMockRepoStrategyEnvironmentForTesting(ctrl)
		e.EXPECT().GetBuildSpecificationValue(eqKey(&model_analysis_pb.BuildSpecification_KeyBuilder{})).Return(buildSpecification)
		return bct.computer.ComputeRepoStrategyValue(
			ctx,
			testBuilderView[model_analysis_pb.RepoStrategy_KeyView](&model_analysis_pb.RepoStrategy_KeyBuilder{}),
			e,
		)
	}

	t.Run("MissingDependency", func(t *testing.T) {
		_, err := compute(model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree]{})
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("Default", func(t *testing.T) {
		// Module extensions and repository rules are evaluated
		// on the default.
		value, err := compute(newBuildSpecificationValue("windows"))
		require.NoError(t, err)
		requireEqualPatchedBuilders(t, func(*model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RepoStrategy_ValueBuilder {
			return (&model_analysis_pb.RepoStrategy_ValueBuilder{}).SetRepoPlatformName("windows")
		}, value)
	})

	t.Run("NoDefault", func(t *testing.T) {
		// Without a default, module extensions and repository
		// rules cannot be evaluated.
		_, err := compute(newBuildSpecificationValue(""))
		require.EqualError(t, err, "no default repo platform is set; use --repo_strategy=<platform> to set one")
	})
}
