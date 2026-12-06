package analysis

import (
	"context"
	"fmt"

	model_command "bonanza.build/pkg/model/command"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/evaluation"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_command_pb "bonanza.build/pkg/proto/model/command"
)

func (baseComputer[TReference, TMetadata]) ComputeRepoEnvironmentValue(ctx context.Context, key model_analysis_pb.RepoEnvironment_KeyView, e RepoEnvironmentEnvironment[TReference, TMetadata]) (PatchedRepoEnvironmentValue[TMetadata], error) {
	buildSpecification := e.GetBuildSpecificationValue(&model_analysis_pb.BuildSpecification_KeyBuilder{})
	if !buildSpecification.IsSet() {
		return PatchedRepoEnvironmentValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	environmentVariables := model_core.Patch(e, model_core.Nested(buildSpecification, buildSpecification.Message.GetRepoEnvironment()))
	return model_core.NewPatchedMessage(
		(&model_analysis_pb.RepoEnvironment_ValueBuilder{}).SetEnvironmentVariables(environmentVariables.Message),
		environmentVariables.Patcher,
	), nil
}

// getRepoEnvironmentVariables returns the environment variables
// contained in a RepoEnvironment value as a map.
func getRepoEnvironmentVariables[TReference any](
	ctx context.Context,
	reader model_parser.MessageObjectReader[TReference, list_pb.ListView[model_command_pb.EnvironmentVariableListView]],
	repoEnvironment model_core.Message[model_analysis_pb.RepoEnvironment_ValueView, TReference],
) (map[string]string, error) {
	environment := map[string]string{}
	var errIter error
	for environmentVariable := range btree.AllLeaves(ctx, reader, model_core.Nested(repoEnvironment, repoEnvironment.Message.GetEnvironmentVariables()), &errIter) {
		name := environmentVariable.Message.GetName()
		value, err := model_command.GetPlainStringTemplateValue(environmentVariable.Message.GetValue())
		if err != nil {
			return nil, fmt.Errorf("environment variable %#v: %w", name, err)
		}
		environment[name] = value
	}
	if errIter != nil {
		return nil, errIter
	}
	return environment, nil
}
