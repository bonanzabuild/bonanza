package analysis

import (
	"context"
	"fmt"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

func (c *baseComputer[TReference, TMetadata]) ComputeDeclaredToolchainsForPatternValue(ctx context.Context, key model_analysis_pb.DeclaredToolchainsForPattern_KeyView, e DeclaredToolchainsForPatternEnvironment[TReference, TMetadata]) (PatchedDeclaredToolchainsForPatternValue[TMetadata], error) {
	targetPattern, err := label.NewCanonicalTargetPattern(key.GetTargetPattern())
	if err != nil {
		return PatchedDeclaredToolchainsForPatternValue[TMetadata]{}, fmt.Errorf("invalid target pattern %#v: %w", key.GetTargetPattern(), err)
	}

	analysisEncoders, gotAnalysisEncoders := getAnalysisEncoders(e)
	if !gotAnalysisEncoders {
		return PatchedDeclaredToolchainsForPatternValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	// Similar to Bazel, only retain targets matched by wildcards if
	// they are instances of toolchain(). Targets referenced
	// explicitly are always retained, and must resolve to a
	// toolchain.
	toolchains := toolchainsByType[TReference]{}
	missingDependencies := false
	var errIter error
	for toolchainLabel := range c.allQueryLabels(
		ctx,
		e,
		&analysisEncoders.Readers,
		targetPattern.ToQueryOfRule(toolchainRuleIdentifier),
		&errIter,
	) {
		declaredToolchain := e.GetDeclaredToolchainValue(
			(&model_analysis_pb.DeclaredToolchain_KeyBuilder{}).SetLabel(toolchainLabel.String()),
		)
		if !declaredToolchain.IsSet() {
			missingDependencies = true
			continue
		}
		toolchains.appendDeclaredToolchain(declaredToolchain)
	}
	if errIter != nil {
		return PatchedDeclaredToolchainsForPatternValue[TMetadata]{}, fmt.Errorf("failed to expand target pattern %#v: %w", targetPattern.String(), errIter)
	}
	if missingDependencies {
		return PatchedDeclaredToolchainsForPatternValue[TMetadata]{}, evaluation.ErrMissingDependency
	}

	toolchainTypes, err := c.buildToolchainTypes(ctx, e, analysisEncoders, toolchains)
	if err != nil {
		return PatchedDeclaredToolchainsForPatternValue[TMetadata]{}, err
	}
	return model_core.NewPatchedMessage(
		(&model_analysis_pb.DeclaredToolchainsForPattern_ValueBuilder{}).SetToolchainTypes(btree.BuildAll(toolchainTypes.Message)),
		toolchainTypes.Patcher,
	), nil
}

// DeclaredToolchainsForPatternEnvironmentForTesting is used to generate
// mocks for testing ComputeDeclaredToolchainsForPatternValue().
type DeclaredToolchainsForPatternEnvironmentForTesting DeclaredToolchainsForPatternEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
