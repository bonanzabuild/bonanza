package analysis

import (
	"context"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeTargetTransitiveReposValue(ctx context.Context, key model_core.Message[model_analysis_pb.TargetTransitiveRepos_KeyView, TReference], e TargetTransitiveReposEnvironment[TReference, TMetadata]) (PatchedTargetTransitiveReposValue[TMetadata], error) {
	configuredTarget := e.GetConfiguredTargetValue(
		model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.ConfiguredTarget_KeyBuilder {
			return (&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).
				SetTarget(model_core.Patch(e, model_core.Nested(key, key.Message.GetTarget())).Merge(patcher))
		}),
	)
	if !configuredTarget.IsSet() {
		return PatchedTargetTransitiveReposValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	transitiveRepos := model_core.Patch(e, model_core.Nested(configuredTarget, configuredTarget.Message.GetAnalyzedTarget().GetTransitiveRepos()))
	return model_core.NewPatchedMessage(
		(&model_analysis_pb.TargetTransitiveRepos_ValueBuilder{}).SetTransitiveRepos(transitiveRepos.Message),
		transitiveRepos.Patcher,
	), nil
}

// TargetTransitiveReposEnvironmentForTesting is used to generate mocks
// for testing ComputeTargetTransitiveReposValue().
type TargetTransitiveReposEnvironmentForTesting TargetTransitiveReposEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
