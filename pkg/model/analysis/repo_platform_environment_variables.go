package analysis

import (
	"context"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeRepoPlatformEnvironmentVariablesValue(ctx context.Context, key model_analysis_pb.RepoPlatformEnvironmentVariables_KeyView, e RepoPlatformEnvironmentVariablesEnvironment[TReference, TMetadata]) (PatchedRepoPlatformEnvironmentVariablesValue[TMetadata], error) {
	repoPlatform := e.GetRegisteredRepoPlatformValue((&model_analysis_pb.RegisteredRepoPlatform_KeyBuilder{}).SetName(key.GetRepoPlatformName()))
	if !repoPlatform.IsSet() {
		return PatchedRepoPlatformEnvironmentVariablesValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	patcher := model_core.NewReferencePatcher[TMetadata]()
	return model_core.NewPatchedMessage(
		(&model_analysis_pb.RepoPlatformEnvironmentVariables_ValueBuilder{}).SetEnvironmentVariables(
			model_core.Patch(e, model_core.Nested(repoPlatform, repoPlatform.Message.GetRepoPlatform().GetEnvironmentVariables())).Merge(patcher),
		),
		patcher,
	), nil
}

// RepoPlatformEnvironmentVariablesEnvironmentForTesting is used to
// generate mocks for testing
// ComputeRepoPlatformEnvironmentVariablesValue().
type RepoPlatformEnvironmentVariablesEnvironmentForTesting RepoPlatformEnvironmentVariablesEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
