package analysis

import (
	"context"
	"errors"
	"sort"
	"strings"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (baseComputer[TReference, TMetadata]) ComputeRepoStrategyValue(ctx context.Context, key model_analysis_pb.RepoStrategy_KeyView, e RepoStrategyEnvironment[TReference, TMetadata]) (PatchedRepoStrategyValue[TMetadata], error) {
	buildSpecification := e.GetBuildSpecificationValue(&model_analysis_pb.BuildSpecification_KeyBuilder{})
	if !buildSpecification.IsSet() {
		return PatchedRepoStrategyValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	repoPlatformName := buildSpecification.Message.GetDefaultRepoPlatformName()
	if repoPlatformName == "" {
		return PatchedRepoStrategyValue[TMetadata]{}, errors.New("build specification does not provide a default repo platform name")
	}
	starlarkIdentifier := key.GetStarlarkIdentifier()
	entries := buildSpecification.Message.GetRepoStrategyEntries()
	if index, ok := sort.Find(
		entries.Len(),
		func(i int) int { return strings.Compare(starlarkIdentifier, entries.At(i).GetStarlarkIdentifier()) },
	); ok {
		repoPlatformName = entries.At(index).GetRepoPlatformName()
	}

	// Only return the name of the repo platform, so that changes to
	// the entries of other module extensions and repository rules
	// don't cause this value to change.
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_analysis_pb.RepoStrategy_ValueBuilder{}).SetRepoPlatformName(repoPlatformName),
	), nil
}

// RepoStrategyEnvironmentForTesting is used to generate mocks for
// testing ComputeRepoStrategyValue().
type RepoStrategyEnvironmentForTesting RepoStrategyEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
