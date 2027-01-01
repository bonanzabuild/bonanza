package analysis_test

import (
	"testing"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestTargetTransitiveRepos(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	// The target should be forwarded in its entirety, including any
	// aspects that are applied to it.
	target := (&model_analysis_pb.TargetIdBuilder{}).
		SetLabel("@@main+//:foo").
		SetVariant(newTestTargetVariant([]*model_starlark_pb.AppliedAspectBuilder{
			(&model_starlark_pb.AppliedAspectBuilder{}).SetIdentifier("@@rules+//:defs.bzl%aspect"),
		}).Build()).
		Build()
	compute := func(configuredTarget model_core.Message[model_analysis_pb.ConfiguredTarget_ValueView, model_core.CreatedObjectTree]) (model_core.PatchedMessage[*model_analysis_pb.TargetTransitiveRepos_ValueBuilder, model_core.CreatedObjectTree], error) {
		e := NewMockTargetTransitiveReposEnvironmentForTesting(ctrl)
		e.EXPECT().GetConfiguredTargetValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ConfiguredTarget_KeyBuilder {
				return (&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).SetTarget(target)
			}),
		).Return(configuredTarget)
		return bct.computer.ComputeTargetTransitiveReposValue(
			ctx,
			testMessageBuilderView[model_analysis_pb.TargetTransitiveRepos_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.TargetTransitiveRepos_KeyBuilder{}).SetTarget(target))),
			e,
		)
	}

	t.Run("MissingConfiguredTarget", func(t *testing.T) {
		_, err := compute(model_core.Message[model_analysis_pb.ConfiguredTarget_ValueView, model_core.CreatedObjectTree]{})
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("Success", func(t *testing.T) {
		value, err := compute(testMessageBuilderView[model_analysis_pb.ConfiguredTarget_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.ConfiguredTarget_ValueBuilder{}).
			SetAnalyzedTarget((&model_analysis_pb.AnalyzedTargetBuilder{}).
				SetTransitiveRepos(newTestRepoNameList("dep+", "main+")).Build()))))
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.TargetTransitiveRepos_ValueBuilder{}).
			SetTransitiveRepos(newTestRepoNameList("dep+", "main+")), value.Message)
	})
}
