package build

import (
	"strings"

	"bonanza.build/pkg/bazelclient/arguments"
	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
)

// GetConfigurations converts the command line build setting overrides
// and platform flags into BuildResult configuration keys.
func GetConfigurations(currentPackage label.CanonicalPackage, buildSettingOverrides []arguments.BuildSettingOverride, hostPlatform, platforms string) []protorecord.Built[model_analysis_pb.BuildResult_Key_ConfigurationView] {
	commonBuildSettingOverrides := make([]*model_analysis_pb.BuildResult_Key_BuildSettingOverrideBuilder, 0, len(buildSettingOverrides)+1)
	rootRepo := currentPackage.GetCanonicalRepo()
	for _, override := range buildSettingOverrides {
		commonBuildSettingOverrides = append(commonBuildSettingOverrides,
			(&model_analysis_pb.BuildResult_Key_BuildSettingOverrideBuilder{}).
				SetLabel(rootRepo.AppendLabel(override.Label).String()).
				SetValue(override.Value))
	}
	commonBuildSettingOverrides = append(commonBuildSettingOverrides,
		(&model_analysis_pb.BuildResult_Key_BuildSettingOverrideBuilder{}).
			SetLabel("@bazel_tools//command_line_option:host_platform").
			SetValue(hostPlatform))

	// Like Bazel, the target platform defaults to the host platform
	// if --platforms is not provided.
	targetPlatforms := strings.FieldsFunc(platforms, func(r rune) bool { return r == ',' })
	if len(targetPlatforms) == 0 {
		targetPlatforms = []string{hostPlatform}
	}
	configurations := make([]protorecord.Built[model_analysis_pb.BuildResult_Key_ConfigurationView], 0, len(targetPlatforms))
	for _, targetPlatform := range targetPlatforms {
		buildSettingOverrides := make([]protorecord.Built[model_analysis_pb.BuildResult_Key_BuildSettingOverrideView], 0, 1+len(commonBuildSettingOverrides))
		buildSettingOverrides = append(buildSettingOverrides, (&model_analysis_pb.BuildResult_Key_BuildSettingOverrideBuilder{}).
			SetLabel("@bazel_tools//command_line_option:platforms").
			SetValue(targetPlatform).Build())
		for _, override := range commonBuildSettingOverrides {
			buildSettingOverrides = append(buildSettingOverrides, override.Build())
		}
		configurations = append(configurations, (&model_analysis_pb.BuildResult_Key_ConfigurationBuilder{}).
			SetBuildSettingOverrides(protorecord.BuildRepeatedMessage(buildSettingOverrides...)).
			Build())
	}
	return configurations
}
