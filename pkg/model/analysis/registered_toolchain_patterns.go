package analysis

import (
	"context"
	"errors"

	"bonanza.build/pkg/dotbazel"
	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	"bonanza.build/pkg/starlark/eval"
)

type registeredToolchainPatternExtractingModuleDotBazelHandler struct {
	labelResolver         label.Resolver
	moduleInstance        label.ModuleInstance
	ignoreDevDependencies bool
	targetPatterns        *[]string
	missingDependencies   *bool
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) BazelDep(name label.Module, version *label.ModuleVersion, repoName *label.ApparentRepo, devDependency bool) error {
	return nil
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) FlagAlias(name string, starlarkFlag label.ApparentLabel) error {
	return nil
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) Module(name label.Module, repoName label.ApparentRepo, bazelCompatibility []string) error {
	return nil
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) RegisterExecutionPlatforms(platformTargetPatterns []label.ApparentTargetPattern, devDependency bool) error {
	return nil
}

func (h *registeredToolchainPatternExtractingModuleDotBazelHandler) RegisterToolchains(toolchainTargetPatterns []label.ApparentTargetPattern, devDependency bool) error {
	if !devDependency || !h.ignoreDevDependencies {
		for _, apparentToolchainTargetPattern := range toolchainTargetPatterns {
			canonicalToolchainTargetPattern, err := label.Canonicalize(h.labelResolver, h.moduleInstance.GetBareCanonicalRepo(), apparentToolchainTargetPattern)
			if err != nil {
				if errors.Is(err, evaluation.ErrMissingDependency) {
					*h.missingDependencies = true
					continue
				}
				return err
			}
			*h.targetPatterns = append(*h.targetPatterns, canonicalToolchainTargetPattern.String())
		}
	}
	return nil
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) UseExtension(extensionBzlFile label.ApparentLabel, extensionName label.StarlarkIdentifier, devDependency, isolate bool) (dotbazel.ModuleExtensionProxy, error) {
	return dotbazel.NullModuleExtensionProxy, nil
}

func (registeredToolchainPatternExtractingModuleDotBazelHandler) UseRepoRule(repoRuleBzlFile label.ApparentLabel, repoRuleName label.StarlarkIdentifier) (dotbazel.RepoRuleProxy, error) {
	return func(thread *eval.Thread, name label.ApparentRepo, devDependency bool, attrs map[string]eval.Value) error {
		return nil
	}, nil
}

func (c *baseComputer[TReference, TMetadata]) ComputeRegisteredToolchainPatternsValue(ctx context.Context, key model_analysis_pb.RegisteredToolchainPatterns_KeyView, e RegisteredToolchainPatternsEnvironment[TReference, TMetadata]) (PatchedRegisteredToolchainPatternsValue[TMetadata], error) {
	var targetPatterns []string
	missingDependencies := false
	if err := c.visitModuleDotBazelFilesBreadthFirst(ctx, e, func(moduleInstance label.ModuleInstance, ignoreDevDependencies bool) dotbazel.ChildHandler {
		return &registeredToolchainPatternExtractingModuleDotBazelHandler{
			labelResolver:         newLabelResolver(e),
			moduleInstance:        moduleInstance,
			ignoreDevDependencies: ignoreDevDependencies,
			targetPatterns:        &targetPatterns,
			missingDependencies:   &missingDependencies,
		}
	}); err != nil {
		return PatchedRegisteredToolchainPatternsValue[TMetadata]{}, err
	}
	if missingDependencies {
		return PatchedRegisteredToolchainPatternsValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	return model_core.NewSimplePatchedMessage[TMetadata](
		(&model_analysis_pb.RegisteredToolchainPatterns_ValueBuilder{}).
			SetTargetPatterns(protorecord.BuildRepeatedString(targetPatterns...)),
	), nil
}

// RegisteredToolchainPatternsEnvironmentForTesting is used to generate
// mocks for testing ComputeRegisteredToolchainPatternsValue().
type RegisteredToolchainPatternsEnvironmentForTesting RegisteredToolchainPatternsEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
