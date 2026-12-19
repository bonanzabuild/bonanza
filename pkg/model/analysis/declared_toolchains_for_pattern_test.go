package analysis_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_core "bonanza.build/pkg/model/core"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestDeclaredToolchainsForPattern(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newEnvironment := func() *MockDeclaredToolchainsForPatternEnvironmentForTesting {
		e := NewMockDeclaredToolchainsForPatternEnvironmentForTesting(ctrl)
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true).AnyTimes()
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).
			AnyTimes()
		return e
	}
	expectToolchain := func(e *MockDeclaredToolchainsForPatternEnvironmentForTesting, l string, value model_core.Message[model_analysis_pb.DeclaredToolchain_ValueView, model_core.CreatedObjectTree]) {
		e.EXPECT().GetDeclaredToolchainValue(
			eqKey((&model_analysis_pb.DeclaredToolchain_KeyBuilder{}).SetLabel(l)),
		).Return(value)
	}
	newDeclaredToolchainValue := func(toolchainType, toolchain string) model_core.Message[model_analysis_pb.DeclaredToolchain_ValueView, model_core.CreatedObjectTree] {
		return testMessageBuilderView[model_analysis_pb.DeclaredToolchain_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.DeclaredToolchain_ValueBuilder{}).
			SetToolchainType(toolchainType).
			SetToolchain((&model_analysis_pb.RegisteredToolchainBuilder{}).
				SetToolchain(toolchain).Build())))
	}
	compute := func(e *MockDeclaredToolchainsForPatternEnvironmentForTesting, targetPattern string) (model_core.PatchedMessage[*model_analysis_pb.DeclaredToolchainsForPattern_ValueBuilder, model_core.CreatedObjectTree], error) {
		return bct.computer.ComputeDeclaredToolchainsForPatternValue(
			ctx,
			testBuilderView[model_analysis_pb.DeclaredToolchainsForPattern_KeyView]((&model_analysis_pb.DeclaredToolchainsForPattern_KeyBuilder{}).
				SetTargetPattern(targetPattern)),
			e,
		)
	}

	t.Run("SingleLabel", func(t *testing.T) {
		// Patterns without wildcards don't need to be expanded.
		e := newEnvironment()
		expectToolchain(e, "@@a+//:x", newDeclaredToolchainValue("@@t+//:type", "@@sdk+//:toolchain"))

		value, err := compute(e, "@@a+//:x")
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.DeclaredToolchainsForPattern_ValueBuilder{}).
			SetToolchainTypes(protorecord.BuildAll([]*model_analysis_pb.RegisteredToolchainTypeNodeBuilder{
				newTestToolchainTypeNode("@@t+//:type", newTestToolchainNode("@@sdk+//:toolchain")),
			})), value.Message)
	})

	t.Run("Wildcard", func(t *testing.T) {
		// Wildcards should only match toolchain() targets.
		e := newEnvironment()
		e.EXPECT().GetQueryExpansionValue(
			eqKey((&model_analysis_pb.QueryExpansion_KeyBuilder{}).SetQuery("rules(@@a+//:all, @@builtins_core+//:exports.bzl%toolchain)")),
		).Return(testMessageBuilderView[model_analysis_pb.QueryExpansion_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.QueryExpansion_ValueBuilder{}).
			SetTargetLabels(protorecord.BuildAll([]*model_analysis_pb.TargetLabelListBuilder{
				(&model_analysis_pb.TargetLabelListBuilder{}).SetLeaf(wellknown.NewStringValue("@@a+//:x")),
				(&model_analysis_pb.TargetLabelListBuilder{}).SetLeaf(wellknown.NewStringValue("@@a+//:y")),
			})))))
		expectToolchain(e, "@@a+//:x", newDeclaredToolchainValue("@@t+//:type", "@@sdk2+//:toolchain"))
		expectToolchain(e, "@@a+//:y", newDeclaredToolchainValue("@@t+//:type", "@@sdk1+//:toolchain"))

		value, err := compute(e, "@@a+//:all")
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.DeclaredToolchainsForPattern_ValueBuilder{}).
			SetToolchainTypes(protorecord.BuildAll([]*model_analysis_pb.RegisteredToolchainTypeNodeBuilder{
				newTestToolchainTypeNode("@@t+//:type", newTestToolchainNode("@@sdk2+//:toolchain"), newTestToolchainNode("@@sdk1+//:toolchain")),
			})), value.Message)
	})
}
