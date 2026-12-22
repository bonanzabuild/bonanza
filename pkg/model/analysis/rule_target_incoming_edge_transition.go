package analysis

import (
	"context"
	"errors"
	"fmt"

	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
)

func (c *baseComputer[TReference, TMetadata]) ComputeRuleTargetIncomingEdgeTransitionValue(ctx context.Context, key model_core.Message[model_analysis_pb.RuleTargetIncomingEdgeTransition_KeyView, TReference], e RuleTargetIncomingEdgeTransitionEnvironment[TReference, TMetadata]) (PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata], error) {
	targetLabel, err := label.NewCanonicalLabel(key.Message.GetLabel())
	if err != nil {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, fmt.Errorf("invalid target label: %w", err)
	}
	targetValue := e.GetTargetValue((&model_analysis_pb.Target_KeyBuilder{}).
		SetLabel(targetLabel.String()))
	if !targetValue.IsSet() {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	targetKind := targetValue.Message.GetDefinition()
	if targetKind.WhichKind() != model_starlark_pb.Target_Definition_RuleTarget_case {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, errors.New("target is not a rule target")
	}
	ruleTarget := model_core.Nested(targetValue, targetKind.GetRuleTarget())
	ruleIdentifier, err := label.NewCanonicalStarlarkIdentifier(ruleTarget.Message.GetRuleIdentifier())
	if err != nil {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, err
	}
	ruleDefinition, err := getRuleDefinition(e, ruleIdentifier)
	if err != nil {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, err
	}
	cfgTransition := ruleDefinition.Message.GetCfgTransition().GetUserDefined()
	if !cfgTransition.IsSet() {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, errors.New("expected a user-defined incoming edge transition")
	}

	// Apply the transition, providing all attr values that don't
	// depend on a configuration.
	analysisEncoders, gotAnalysisEncoders := getAnalysisEncoders(e)
	starlarkValueEncoders, gotStarlarkValueEncoders := getStarlarkValueEncoders(e)
	allBuiltinsModulesNames := e.GetBuiltinsModuleNamesValue(&model_analysis_pb.BuiltinsModuleNames_KeyBuilder{})
	if !gotAnalysisEncoders || !gotStarlarkValueEncoders || !allBuiltinsModulesNames.IsSet() {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	thread, err := c.newStarlarkThread(ctx, e, starlarkValueEncoders, allBuiltinsModulesNames.Message.GetBuiltinsModuleNames().ToSlice())
	if err != nil {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, err
	}
	_, edgeTransitionAttrValues, err := getConfigurationFreeAttrValues[TReference, TMetadata](
		thread,
		starlarkValueEncoders,
		targetLabel,
		ruleTarget,
		ruleDefinition,
	)
	if err != nil {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, err
	}

	transitionResult, err := c.performUserDefinedTransitionCached(
		ctx,
		e,
		analysisEncoders,
		starlarkValueEncoders,
		model_core.Nested(ruleDefinition, cfgTransition),
		model_core.Nested(key, key.Message.GetConfigurationReference()),
		model_starlark.NewStructFromDict[TReference, TMetadata](nil, edgeTransitionAttrValues),
	)
	if err != nil {
		if errors.Is(err, errTransitionDependsOnAttrs) {
			return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, fmt.Errorf("incoming edge transition used by rule %#v: %w", ruleIdentifier.String(), err)
		}
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, err
	}
	entries := transitionResult.Message.GetEntries()
	if l := entries.Len(); l != 1 {
		return PatchedRuleTargetIncomingEdgeTransitionValue[TMetadata]{}, fmt.Errorf("incoming edge transition used by rule %#v is a 1:%d transition, while a 1:1 transition was expected", ruleIdentifier.String(), l)
	}
	reference := model_core.Patch(e, model_core.Nested(transitionResult, entries.At(0).GetOutputConfigurationReference()))
	return model_core.NewPatchedMessage(
		(&model_analysis_pb.RuleTargetIncomingEdgeTransition_ValueBuilder{}).
			SetOutputConfigurationReference(reference.Message),
		reference.Patcher,
	), nil
}
