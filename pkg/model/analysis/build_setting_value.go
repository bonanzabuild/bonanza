package analysis

import (
	"context"
	"fmt"
	"strings"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/btree"
	"bonanza.build/pkg/model/evaluation"
	model_starlark "bonanza.build/pkg/model/starlark"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
)

var featureFlagInfoProviderIdentifier = util.Must(label.NewCanonicalStarlarkIdentifier("@@builtins_core+//:exports.bzl%FeatureFlagInfo"))

// getBuildSettingValueFromConfiguration looks up the value of a build
// setting in the build setting overrides contained in a configuration.
// The label of the build setting must already have its aliases
// expanded. If the configuration does not contain an override for the
// build setting, an unset message is returned.
func getBuildSettingValueFromConfiguration[TReference object.BasicReference](
	ctx context.Context,
	analysisReaders *Readers[TReference],
	buildSettingLabel string,
	configurationReference model_core.Message[model_core_pb.DecodableReferenceView, TReference],
) (model_core.Message[model_starlark_pb.ValueView, TReference], error) {
	buildSettingOverride, err := btree.Find(
		ctx,
		analysisReaders.BuildSettingOverride,
		getBuildSettingOverridesFromReference(configurationReference),
		buildSettingOverrideListSummarizer,
		func(leaf model_starlark_pb.BuildSettingOverrideView) int {
			return strings.Compare(buildSettingLabel, leaf.GetLabel())
		},
		func(firstKey string) int {
			return strings.Compare(buildSettingLabel, firstKey)
		},
	)
	if err != nil || !buildSettingOverride.IsSet() {
		return model_core.Message[model_starlark_pb.ValueView, TReference]{}, err
	}
	return model_core.Nested(buildSettingOverride, buildSettingOverride.Message.GetValue()), nil
}

type getFeatureFlagInfoValueEnvironment[TReference any, TMetadata model_core.ReferenceMetadata] interface {
	model_core.ExistingObjectCapturer[TReference, TMetadata]
	TargetProviderValueGetter[TReference, TMetadata]
}

// getFeatureFlagInfoValue configures a target and returns the value
// contained in its FeatureFlagInfo provider. If the target does not
// yield FeatureFlagInfo, an unset message is returned.
func getFeatureFlagInfoValue[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata](
	ctx context.Context,
	e getFeatureFlagInfoValueEnvironment[TReference, TMetadata],
	valueReaders *model_starlark.ValueReaders[TReference],
	targetLabel string,
	configurationReference model_core.Message[model_core_pb.DecodableReferenceView, TReference],
) (model_core.Message[model_starlark_pb.ValueView, TReference], error) {
	featureFlagProvider := e.GetTargetProviderValue(
		model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[TMetadata]) *model_analysis_pb.TargetProvider_KeyBuilder {
			return (&model_analysis_pb.TargetProvider_KeyBuilder{}).
				SetTarget((&model_analysis_pb.TargetIdBuilder{}).
					SetLabel(targetLabel).
					SetVariant(newTargetVariant(patcher, e, model_core.Patch(e, configurationReference).Merge(patcher), model_core.Message[[]model_starlark_pb.AppliedAspectView, TReference]{}).Build()).Build()).
				SetProviderIdentifier(featureFlagInfoProviderIdentifier.String())
		}),
	)
	if !featureFlagProvider.IsSet() {
		return model_core.Message[model_starlark_pb.ValueView, TReference]{}, evaluation.ErrMissingDependency
	}
	fields := featureFlagProvider.Message.GetFields()
	if !fields.IsSet() {
		return model_core.Message[model_starlark_pb.ValueView, TReference]{}, nil
	}
	value, err := model_starlark.GetStructFieldValue(
		ctx,
		valueReaders.ListView,
		model_core.Nested(featureFlagProvider, fields),
		"value",
	)
	if err != nil {
		return model_core.Message[model_starlark_pb.ValueView, TReference]{}, fmt.Errorf("failed to obtain field \"value\" of FeatureFlagInfo provider of target %#v: %w", targetLabel, err)
	}
	return value, nil
}

type getBuildSettingValueEnvironment[TReference any, TMetadata model_core.ReferenceMetadata] interface {
	model_core.ExistingObjectCapturer[TReference, TMetadata]
	BuildSettingValueValueGetter[TReference, TMetadata]
}

// getBuildSettingValue returns the value of a build setting in a given
// configuration.
//
// For build settings written in Starlark, this is the value as seen by
// transitions and ctx.build_setting_value. When matching the flag_values
// of a config_setting(), getConfigSettingFlagValue() should be used.
func (*baseComputer[TReference, TMetadata]) getBuildSettingValue(
	ctx context.Context,
	e getBuildSettingValueEnvironment[TReference, TMetadata],
	analysisReaders *Readers[TReference],
	fromPackage label.CanonicalPackage,
	buildSettingLabel label.CanonicalLabel,
	configurationReference model_core.Message[model_core_pb.DecodableReferenceView, TReference],
) (model_core.Message[model_starlark_pb.ValueView, TReference], error) {
	if fromPackage == buildSettingLabel.GetCanonicalPackage() {
		// Fast path: Targets are always visible from within
		// their own package, so there is no need to check
		// visibility. Attempt to look up the value in the
		// configuration directly. This doesn't yield any
		// results if the label refers to an alias, as
		// configurations only contain labels of actual build
		// settings.
		if value, err := getBuildSettingValueFromConfiguration(
			ctx,
			analysisReaders,
			buildSettingLabel.String(),
			configurationReference,
		); err != nil || value.IsSet() {
			return value, err
		}
	}

	// Slow path: Expand aliases, check visibility, and fall back to
	// the build setting's default value.
	patchedConfigurationReference := model_core.Patch(e, configurationReference)
	buildSettingValue := e.GetBuildSettingValueValue(
		model_core.NewPatchedMessage(
			(&model_analysis_pb.BuildSettingValue_KeyBuilder{}).
				SetFromPackage(fromPackage.String()).
				SetLabel(buildSettingLabel.String()).
				SetConfigurationReference(patchedConfigurationReference.Message),
			patchedConfigurationReference.Patcher,
		),
	)
	if !buildSettingValue.IsSet() {
		return model_core.Message[model_starlark_pb.ValueView, TReference]{}, evaluation.ErrMissingDependency
	}
	return model_core.Nested(buildSettingValue, buildSettingValue.Message.GetValue()), nil
}

func (*baseComputer[TReference, TMetadata]) ComputeBuildSettingValueValue(ctx context.Context, key model_core.Message[model_analysis_pb.BuildSettingValue_KeyView, TReference], e BuildSettingValueEnvironment[TReference, TMetadata]) (PatchedBuildSettingValueValue[TMetadata], error) {
	analysisReaders, gotAnalysisReaders := getAnalysisReaders(e)
	valueReaders, gotValueReaders := getStarlarkValueReaders(e)

	// Expand aliases and check visibility.
	configurationReference := model_core.Nested(key, key.Message.GetConfigurationReference())
	patchedConfigurationReference := model_core.Patch(e, configurationReference)
	visibleTargetValue := e.GetVisibleTargetValue(
		model_core.NewPatchedMessage(
			(&model_analysis_pb.VisibleTarget_KeyBuilder{}).
				SetConfigurationReference(patchedConfigurationReference.Message).
				SetFromPackage(key.Message.GetFromPackage()).
				SetToLabel(key.Message.GetLabel()).
				SetStopAtLabelSetting(true),
			patchedConfigurationReference.Patcher,
		),
	)
	if !visibleTargetValue.IsSet() || !gotAnalysisReaders || !gotValueReaders {
		return PatchedBuildSettingValueValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	visibleBuildSettingLabel := visibleTargetValue.Message.GetLabel()

	newValue := func(value model_core.Message[model_starlark_pb.ValueView, TReference]) PatchedBuildSettingValueValue[TMetadata] {
		patchedValue := model_core.Patch(e, value)
		return model_core.NewPatchedMessage(
			(&model_analysis_pb.BuildSettingValue_ValueBuilder{}).SetValue(patchedValue.Message),
			patchedValue.Patcher,
		)
	}

	// If the configuration contains an override for the build
	// setting, it takes precedence over the default value.
	if value, err := getBuildSettingValueFromConfiguration(
		ctx,
		analysisReaders,
		visibleBuildSettingLabel,
		configurationReference,
	); err != nil {
		return PatchedBuildSettingValueValue[TMetadata]{}, err
	} else if value.IsSet() {
		return newValue(value), nil
	}

	// No override present. Obtain the default value of the build
	// setting.
	targetValue := e.GetTargetValue((&model_analysis_pb.Target_KeyBuilder{}).
		SetLabel(visibleBuildSettingLabel))
	if !targetValue.IsSet() {
		return PatchedBuildSettingValueValue[TMetadata]{}, evaluation.ErrMissingDependency
	}
	targetKind := targetValue.Message.GetDefinition()
	if !targetKind.IsSet() {
		return PatchedBuildSettingValueValue[TMetadata]{}, fmt.Errorf("build setting %#v does not exist", visibleBuildSettingLabel)
	}
	switch targetKind.WhichKind() {
	case model_starlark_pb.Target_Definition_LabelSetting_case:
		// Build setting is a label_setting() or label_flag().
		buildSettingDefault := stringToStarlarkLabelOrNone(targetKind.GetLabelSetting().GetBuildSettingDefault())
		if targetKind.GetLabelSetting().GetSingletonList() {
			buildSettingDefault = (&model_starlark_pb.ValueBuilder{}).
				SetList((&list_pb.ListBuilder[model_starlark_pb.ValueListView]{}).
					SetElements(protorecord.BuildRepeatedMessage((&model_starlark_pb.ValueListBuilder{}).SetLeaf(buildSettingDefault.Build()).Build())).Build())
		}
		return model_core.NewSimplePatchedMessage[TMetadata](
			(&model_analysis_pb.BuildSettingValue_ValueBuilder{}).SetValue(buildSettingDefault.Build()),
		), nil
	case model_starlark_pb.Target_Definition_RuleTarget_case:
		if bs := targetKind.GetRuleTarget().GetBuildSetting(); bs.IsSet() {
			// Build setting that is written in Starlark.
			return newValue(model_core.Nested(targetValue, bs.GetDefault())), nil
		}

		// Not a build setting, but the target may provide
		// FeatureFlagInfo if configured.
		featureFlagValue, err := getFeatureFlagInfoValue(ctx, e, valueReaders, visibleBuildSettingLabel, configurationReference)
		if err != nil {
			return PatchedBuildSettingValueValue[TMetadata]{}, err
		}
		if !featureFlagValue.IsSet() {
			return PatchedBuildSettingValueValue[TMetadata]{}, fmt.Errorf("rule %#v used by build setting %#v does not have \"build_setting\" set, nor does it yield provider FeatureFlagInfo", targetKind.GetRuleTarget().GetRuleIdentifier(), visibleBuildSettingLabel)
		}
		return newValue(featureFlagValue), nil
	default:
		return PatchedBuildSettingValueValue[TMetadata]{}, fmt.Errorf("target %#v is not a build setting or rule target", visibleBuildSettingLabel)
	}
}

// BuildSettingValueEnvironmentForTesting is used to generate mocks for
// testing ComputeBuildSettingValueValue().
type BuildSettingValueEnvironmentForTesting BuildSettingValueEnvironment[model_core.CreatedObjectTree, model_core.CreatedObjectTree]
