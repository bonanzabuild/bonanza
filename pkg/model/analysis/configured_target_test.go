package analysis_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestConfiguredTargetWithAspects(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newEnvironment := func() *MockConfiguredTargetEnvironmentForTesting {
		e := NewMockConfiguredTargetEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).
			AnyTimes()
		return e
	}
	expectTarget := func(e *MockConfiguredTargetEnvironmentForTesting, label string, definition *model_starlark_pb.Target_DefinitionBuilder) {
		e.EXPECT().GetTargetValue(
			eqKey((&model_analysis_pb.Target_KeyBuilder{}).SetLabel(label)),
		).Return(testMessageBuilderView[model_analysis_pb.Target_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.Target_ValueBuilder{}).
			SetDefinition(definition.Build()))))
	}
	expectGeneratingRuleAspects := func(e *MockConfiguredTargetEnvironmentForTesting, aspectIdentifiers []string, aspectIndices []uint32) {
		e.EXPECT().GetGeneratingRuleAspectsValue(
			eqKey((&model_analysis_pb.GeneratingRuleAspects_KeyBuilder{}).SetAspectIdentifiers(protorecord.BuildRepeatedString(aspectIdentifiers...))),
		).Return(testMessageBuilderView[model_analysis_pb.GeneratingRuleAspects_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](setTestIntList(&model_analysis_pb.GeneratingRuleAspects_ValueBuilder{}, aspectIndices, (*model_analysis_pb.GeneratingRuleAspects_ValueBuilder).SetAspectIndices))))
	}
	compute := func(e *MockConfiguredTargetEnvironmentForTesting, label string, aspects ...*model_starlark_pb.AppliedAspectBuilder) (model_core.PatchedMessage[*model_analysis_pb.ConfiguredTarget_ValueBuilder, model_core.CreatedObjectTree], error) {
		value, err := bct.computer.ComputeConfiguredTargetValue(
			ctx,
			testMessageBuilderView[model_analysis_pb.ConfiguredTarget_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).
				SetTarget((&model_analysis_pb.TargetIdBuilder{}).
					SetLabel(label).
					SetVariant(newTestTargetVariant(aspects).Build()).Build()))),
			e,
		)
		if err != nil {
			return model_core.PatchedMessage[*model_analysis_pb.ConfiguredTarget_ValueBuilder, model_core.CreatedObjectTree]{}, err
		}
		return value, nil
	}
	aspect1 := (&model_starlark_pb.AppliedAspectBuilder{}).
		SetIdentifier("@@rules+//:defs.bzl%aspect1")
	aspect2 := (&model_starlark_pb.AppliedAspectBuilder{}).
		SetIdentifier("@@rules+//:defs.bzl%aspect2")
	aspect3 := (&model_starlark_pb.AppliedAspectBuilder{}).
		SetIdentifier("@@rules+//:defs.bzl%aspect3")
	predeclaredOutputFileTarget := (&model_starlark_pb.Target_DefinitionBuilder{}).
		SetPredeclaredOutputFileTarget((&model_starlark_pb.PredeclaredOutputFileTargetBuilder{}).
			SetOwnerTargetName("foo").Build())

	t.Run("MissingTarget", func(t *testing.T) {
		e := newEnvironment()
		e.EXPECT().GetTargetValue(gomock.Any()).
			Return(model_core.Message[model_analysis_pb.Target_ValueView, model_core.CreatedObjectTree]{})

		_, err := compute(e, "@@main+//:foo", aspect1)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("SourceFile", func(t *testing.T) {
		// Aspects never apply to source files.
		e := newEnvironment()
		expectTarget(e, "@@main+//:foo.txt", (&model_starlark_pb.Target_DefinitionBuilder{}).
			SetSourceFileTarget((&model_starlark_pb.SourceFileTargetBuilder{}).Build()))

		value, err := compute(e, "@@main+//:foo.txt", aspect1)
		require.NoError(t, err)
		requireEqualBuilders(t, &model_analysis_pb.ConfiguredTarget_ValueBuilder{}, value.Message)
	})

	t.Run("PackageGroup", func(t *testing.T) {
		e := newEnvironment()
		expectTarget(e, "@@main+//:group", (&model_starlark_pb.Target_DefinitionBuilder{}).
			SetPackageGroup((&model_starlark_pb.PackageGroupBuilder{}).Build()))

		value, err := compute(e, "@@main+//:group", aspect1)
		require.NoError(t, err)
		requireEqualBuilders(t, &model_analysis_pb.ConfiguredTarget_ValueBuilder{}, value.Message)
	})

	t.Run("PredeclaredOutputFileNotApplyingToGeneratingRules", func(t *testing.T) {
		// If the last aspect does not set
		// apply_to_generating_rules, it does not apply.
		e := newEnvironment()
		expectTarget(e, "@@main+//:foo.out", predeclaredOutputFileTarget)
		expectGeneratingRuleAspects(e, []string{aspect1.GetIdentifier(), aspect2.GetIdentifier()}, []uint32{0})

		value, err := compute(e, "@@main+//:foo.out", aspect1, aspect2)
		require.NoError(t, err)
		requireEqualBuilders(t, &model_analysis_pb.ConfiguredTarget_ValueBuilder{}, value.Message)
	})

	t.Run("PredeclaredOutputFileApplyingToGeneratingRules", func(t *testing.T) {
		// If the last aspect sets apply_to_generating_rules, it
		// is applied to the rule target that generates the
		// output file. Preceding aspects that don't set
		// apply_to_generating_rules are omitted.
		e := newEnvironment()
		expectTarget(e, "@@main+//:foo.out", predeclaredOutputFileTarget)
		expectGeneratingRuleAspects(e, []string{aspect1.GetIdentifier(), aspect2.GetIdentifier(), aspect3.GetIdentifier()}, []uint32{1, 2})
		ownerProviderInstances := []*model_starlark_pb.StructBuilder{(&model_starlark_pb.StructBuilder{}).
			SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).Build()).
			SetProviderInstanceProperties((&model_starlark_pb.Provider_InstancePropertiesBuilder{}).
				SetProviderIdentifier("@@rules+//:defs.bzl%AInfo").Build())}
		e.EXPECT().GetConfiguredTargetValue(
			eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ConfiguredTarget_KeyBuilder {
				return (&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).
					SetTarget((&model_analysis_pb.TargetIdBuilder{}).
						SetLabel("@@main+//:foo").
						SetVariant(newTestTargetVariant([]*model_starlark_pb.AppliedAspectBuilder{aspect2, aspect3}).Build()).Build())
			}),
		).Return(newBuilderView[model_analysis_pb.ConfiguredTarget_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.ConfiguredTarget_ValueBuilder {
			return (&model_analysis_pb.ConfiguredTarget_ValueBuilder{}).SetAnalyzedTarget(setTestMessages(&model_analysis_pb.AnalyzedTargetBuilder{}, ownerProviderInstances, (*model_analysis_pb.AnalyzedTargetBuilder).SetProviderInstances).Build())
		}))

		value, err := compute(e, "@@main+//:foo.out", aspect1, aspect2, aspect3)
		require.NoError(t, err)
		requireEqualBuilders(t, (&model_analysis_pb.ConfiguredTarget_ValueBuilder{}).SetAnalyzedTarget(setTestMessages(&model_analysis_pb.AnalyzedTargetBuilder{}, ownerProviderInstances, (*model_analysis_pb.AnalyzedTargetBuilder).SetProviderInstances).Build()), value.Message)
	})
}

func TestConfiguredTargetAnalyzedTarget(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	newEnvironment := func(definition *model_starlark_pb.Target_DefinitionBuilder) *MockConfiguredTargetEnvironmentForTesting {
		e := NewMockConfiguredTargetEnvironmentForTesting(ctrl)
		e.EXPECT().CaptureExistingObject(gomock.Any()).
			DoAndReturn(func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
				return reference
			}).
			AnyTimes()
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true).AnyTimes()
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true).AnyTimes()
		e.EXPECT().GetFileCreationParametersObject(gomock.Any()).Return(bct.newFileCreationParameters(), true).AnyTimes()
		e.EXPECT().GetEmptyDefaultInfoValue(gomock.Any()).
			Return(testMessageBuilderView[model_analysis_pb.EmptyDefaultInfo_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.EmptyDefaultInfo_ValueBuilder{}).
				SetDefaultInfo((&model_starlark_pb.StructBuilder{}).
					SetFields((&model_starlark_pb.Struct_FieldsBuilder{}).Build()).
					SetProviderInstanceProperties((&model_starlark_pb.Provider_InstancePropertiesBuilder{}).
						SetProviderIdentifier("@@builtins_core+//:exports.bzl%DefaultInfo").Build()).Build())))).
			AnyTimes()
		e.EXPECT().GetTargetValue(eqKey((&model_analysis_pb.Target_KeyBuilder{}).SetLabel("@@main+//:foo"))).
			Return(testMessageBuilderView[model_analysis_pb.Target_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.Target_ValueBuilder{}).
				SetDefinition(definition.Build()))))
		return e
	}
	compute := func(e *MockConfiguredTargetEnvironmentForTesting) (model_core.PatchedMessage[*model_analysis_pb.ConfiguredTarget_ValueBuilder, model_core.CreatedObjectTree], error) {
		return bct.computer.ComputeConfiguredTargetValue(
			ctx,
			testMessageBuilderView[model_analysis_pb.ConfiguredTarget_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.ConfiguredTarget_KeyBuilder{}).
				SetTarget((&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@main+//:foo").Build()))),
			e,
		)
	}
	requireTransitiveRepos := func(t *testing.T, expected []string, value *model_analysis_pb.ConfiguredTarget_ValueBuilder) {
		var actual []string
		for node := range testBuilderView[model_analysis_pb.ConfiguredTarget_ValueView](value).GetAnalyzedTarget().GetTransitiveRepos().Values() {
			actual = append(actual, node.GetLeaf().GetValue())
		}
		require.Equal(t, expected, actual)
	}

	for name, params := range map[string]struct {
		definition       *model_starlark_pb.Target_DefinitionBuilder
		expectedRuleKind string
	}{
		"PackageGroup": {
			definition: (&model_starlark_pb.Target_DefinitionBuilder{}).
				SetPackageGroup((&model_starlark_pb.PackageGroupBuilder{}).Build()),
		},
		"SourceFile": {
			definition: (&model_starlark_pb.Target_DefinitionBuilder{}).
				SetSourceFileTarget((&model_starlark_pb.SourceFileTargetBuilder{}).Build()),
		},
		"TestSuite": {
			definition: (&model_starlark_pb.Target_DefinitionBuilder{}).
				SetTestSuite((&model_starlark_pb.TestSuiteBuilder{}).Build()),
			expectedRuleKind: "test_suite",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Targets without any dependencies only list
			// the repo containing the target.
			value, err := compute(newEnvironment(params.definition))
			require.NoError(t, err)
			requireTransitiveRepos(t, []string{"main+"}, value.Message)

			// Of these, only test suites are rule targets.
			require.Equal(t, params.expectedRuleKind, testBuilderView[model_analysis_pb.ConfiguredTarget_ValueView](value.Message).GetAnalyzedTarget().GetRuleKind())
		})
	}

	predeclaredOutputFile := (&model_starlark_pb.Target_DefinitionBuilder{}).
		SetPredeclaredOutputFileTarget((&model_starlark_pb.PredeclaredOutputFileTargetBuilder{}).
			SetOwnerTargetName("rule").Build())
	ownerKey := eqPatchedBuilder(func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.TargetTransitiveRepos_KeyBuilder {
		return (&model_analysis_pb.TargetTransitiveRepos_KeyBuilder{}).
			SetTarget((&model_analysis_pb.TargetIdBuilder{}).SetLabel("@@main+//:rule").Build())
	})

	t.Run("PredeclaredOutputFileMissingOwner", func(t *testing.T) {
		e := newEnvironment(predeclaredOutputFile)
		e.EXPECT().GetTargetTransitiveReposValue(ownerKey).
			Return(model_core.Message[model_analysis_pb.TargetTransitiveRepos_ValueView, model_core.CreatedObjectTree]{})

		_, err := compute(e)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("PredeclaredOutputFile", func(t *testing.T) {
		// Predeclared output files use the transitive repos of
		// the rule target that generates them.
		e := newEnvironment(predeclaredOutputFile)
		e.EXPECT().GetTargetTransitiveReposValue(ownerKey).
			Return(testMessageBuilderView[model_analysis_pb.TargetTransitiveRepos_ValueView](model_core.NewSimpleMessage[model_core.CreatedObjectTree]((&model_analysis_pb.TargetTransitiveRepos_ValueBuilder{}).
				SetTransitiveRepos(newTestRepoNameList("dep+", "main+")))))

		value, err := compute(e)
		require.NoError(t, err)
		requireTransitiveRepos(t, []string{"dep+", "main+"}, value.Message)
	})
}
