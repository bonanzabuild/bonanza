package analysis_test

import (
	"encoding/base64"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRegisteredExecutionPlatforms(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newEnvironment := func(rootModuleDotBazel string) *MockRegisteredExecutionPlatformsEnvironmentForTesting {
		e := NewMockRegisteredExecutionPlatformsEnvironmentForTesting(ctrl)
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true).AnyTimes()
		e.EXPECT().GetFileAccessParametersObject(gomock.Any()).Return(bct.newFileReader(), true).AnyTimes()
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true).AnyTimes()
		e.EXPECT().GetModulesWithMultipleVersionsObject(gomock.Any()).Return(map[label.Module]model_analysis.OverrideVersions{}, true)
		e.EXPECT().GetRootModuleValue(gomock.Any()).
			Return(testMessageBuilderView[model_analysis_pb.RootModule_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
				(&model_analysis_pb.RootModule_ValueBuilder{}).SetRootModuleName("my_module"),
			)))
		for moduleInstance, contents := range map[string]string{
			"my_module+":   rootModuleDotBazel,
			"bazel_tools+": "module(name = \"bazel_tools\")\n",
		} {
			e.EXPECT().GetModuleDotBazelContentsValue(
				eqKey((&model_analysis_pb.ModuleDotBazelContents_KeyBuilder{}).SetModuleInstance(moduleInstance)),
			).Return(newTestModuleDotBazelContentsValue(contents))
		}
		return e
	}

	t.Run("Alias", func(t *testing.T) {
		// Like toolchains, execution platforms may be registered
		// through an alias(). The resulting label should be that
		// of the underlying platform() target.
		e := newEnvironment("module(name = \"my_module\")\nregister_execution_platforms(\"//:alias\")\n")
		e.EXPECT().GetVisibleTargetValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.VisibleTarget_KeyBuilder {
				return (&model_analysis_pb.VisibleTarget_KeyBuilder{}).
					SetFromPackage("@@my_module+").
					SetToLabel("@@my_module+//:alias")
			}),
		).Return(testMessageBuilderView[model_analysis_pb.VisibleTarget_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.VisibleTarget_ValueBuilder{}).
			SetLabel("@@platforms+//host"))))
		publicKey := []byte("Public key")
		e.EXPECT().GetTargetProviderValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetProvider_KeyBuilder {
				return (&model_analysis_pb.TargetProvider_KeyBuilder{}).
					SetTarget((&model_analysis_pb.TargetIdBuilder{}).
						SetLabel("@@platforms+//host").Build()).
					SetProviderIdentifier("@@builtins_core+//:exports.bzl%PlatformInfo")
			}),
		).Return(testMessageBuilderView[model_analysis_pb.TargetProvider_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.TargetProvider_ValueBuilder{}).
			SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).
				SetKeys(protorecord.BuildRepeatedString("constraints", "exec_pkix_public_key")).
				SetValues(protorecord.BuildRepeatedMessage(
					(&model_starlark_pb.ValueListBuilder{}).
						SetLeaf((&model_starlark_pb.ValueBuilder{}).
							SetDict((&model_starlark_pb.DictBuilder{}).Build()).Build()).Build(),
					(&model_starlark_pb.ValueListBuilder{}).
						SetLeaf(newStringValue(base64.StdEncoding.EncodeToString(publicKey)).Build()).Build(),
				)).Build()))))

		value, err := bct.computer.ComputeRegisteredExecutionPlatformsValue(
			ctx,
			testBuilderView[model_analysis_pb.RegisteredExecutionPlatforms_KeyView](&model_analysis_pb.RegisteredExecutionPlatforms_KeyBuilder{}),
			e,
		)
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.RegisteredExecutionPlatforms_ValueBuilder{}).
			SetExecutionPlatforms(protorecord.BuildRepeatedMessage((&model_analysis_pb.ExecutionPlatformBuilder{}).
				SetLabel("@@platforms+//host").
				SetExecPkixPublicKey(publicKey).Build())), value.Message)
	})
}
