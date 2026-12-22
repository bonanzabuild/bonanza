package analysis

import (
	"context"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeRegisteredRepoPlatformHasWorkersValue(ctx context.Context, key model_analysis_pb.RegisteredRepoPlatformHasWorkers_KeyView, e RegisteredRepoPlatformHasWorkersEnvironment[TReference, TMetadata]) (PatchedRegisteredRepoPlatformHasWorkersValue[TMetadata], error) {
	repoPlatform := e.GetRegisteredRepoPlatformValue((&model_analysis_pb.RegisteredRepoPlatform_KeyBuilder{}).SetName(key.GetRepoPlatformName()))
	if !repoPlatform.IsSet() {
		return PatchedRegisteredRepoPlatformHasWorkersValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_analysis_pb.RegisteredRepoPlatformHasWorkers_ValueBuilder{}).
			SetHasWorkers(len(repoPlatform.Message.GetRepoPlatform().GetExecPkixPublicKey()) > 0),
	), nil
}

// RegisteredRepoPlatformHasWorkersEnvironmentForTesting is used to
// generate mocks for testing
// ComputeRegisteredRepoPlatformHasWorkersValue().
type RegisteredRepoPlatformHasWorkersEnvironmentForTesting RegisteredRepoPlatformHasWorkersEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
