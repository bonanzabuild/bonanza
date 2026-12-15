package analysis_test

import (
	"context"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestConfiguredQueryResult(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	e := NewMockConfiguredQueryResultEnvironmentForTesting(ctrl)
	e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true).AnyTimes()
	e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(bct.newStarlarkValueEncoders(), true).AnyTimes()
	e.EXPECT().GetRootModuleValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.RootModule_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.RootModule_ValueBuilder{}).SetRootModuleName("main").Build(),
		),
	)).AnyTimes()
	e.EXPECT().GetBuiltinsModuleNamesValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.BuiltinsModuleNames_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.BuiltinsModuleNames_ValueBuilder{}).SetBuiltinsModuleNames(protorecord.BuildRepeatedString()).Build(),
		),
	)).AnyTimes()
	e.EXPECT().GetFileCreationParametersObject(gomock.Any()).Return(bct.newFileCreationParameters(), true).AnyTimes()
	e.EXPECT().CaptureCreatedObject(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, createdObject model_core.CreatedObject[model_core.CreatedObjectTree]) (model_core.CreatedObjectTree, error) {
			return model_core.CreatedObjectTree(createdObject), nil
		},
	).AnyTimes()
	e.EXPECT().CaptureExistingObject(gomock.Any()).DoAndReturn(
		func(reference model_core.CreatedObjectTree) model_core.CreatedObjectTree {
			return reference
		},
	).AnyTimes()
	e.EXPECT().GetCanonicalRepoNameValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.CanonicalRepoName_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.CanonicalRepoName_ValueBuilder{}).SetToCanonicalRepo("main+").Build(),
		),
	)).AnyTimes()

	e.EXPECT().GetQueryExpansionValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.QueryExpansion_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			setTestMessages(&model_analysis_pb.QueryExpansion_ValueBuilder{}, newTargetLabels("@@main+//:x"), (*model_analysis_pb.QueryExpansion_ValueBuilder).SetTargetLabels),
		),
	))
	e.EXPECT().GetVisibleTargetValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.VisibleTarget_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.VisibleTarget_ValueBuilder{}).SetLabel("@@main+//:x").Build(),
		),
	))
	e.EXPECT().GetTargetValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.Target_ValueView](newSourceFileTargetValue()))
	e.EXPECT().GetTargetIncomingEdgeTransitionValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.TargetIncomingEdgeTransition_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.TargetIncomingEdgeTransition_ValueBuilder{}).Build(),
		),
	))
	fileBuilder := (&model_starlark_pb.FileBuilder{}).SetLabel("@@main+//:x")
	e.EXPECT().GetTargetProviderValue(gomock.Any()).Return(testMessageBuilderView[model_analysis_pb.TargetProvider_ValueView](
		model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.TargetProvider_ValueBuilder{}).SetFields(
				(&model_starlark_pb.Struct_FieldsBuilder{}).
					SetKeys(protorecord.BuildRepeatedString("files")).
					SetValues(protorecord.BuildRepeatedMessage(
						(&model_starlark_pb.ValueListBuilder{}).SetLeaf(
							(&model_starlark_pb.ValueBuilder{}).SetDepset(
								(&model_starlark_pb.DepsetBuilder{}).SetElements(protorecord.BuildRepeatedMessage(
									(&model_starlark_pb.ValueListBuilder{}).SetLeaf(
										(&model_starlark_pb.ValueBuilder{}).SetFile(fileBuilder.Build()).Build(),
									).Build(),
								)).Build(),
							).Build(),
						).Build(),
					)).Build(),
			).Build(),
		),
	))

	value, err := bct.computer.ComputeConfiguredQueryResultValue(
		ctx,
		testMessageBuilderView[model_analysis_pb.ConfiguredQueryResult_KeyView](model_core.NewSimpleMessage[model_core.CreatedObjectTree](
			(&model_analysis_pb.ConfiguredQueryResult_KeyBuilder{}).
				SetQuery("@@main+//:x").
				SetConfigurations(protorecord.BuildRepeatedMessage((&model_analysis_pb.BuildResult_Key_ConfigurationBuilder{}).Build())).Build(),
		)).Message,
		e,
	)
	require.NoError(t, err)
	filePath, err := model_starlark.FileGetInputRootPath(
		model_core.NewSimpleMessage[object.LocalReference](testBuilderView[model_starlark_pb.FileView](fileBuilder.Build())),
		nil,
	)
	require.NoError(t, err)
	requireEqualBuilders(t, (&model_analysis_pb.ConfiguredQueryResult_ValueBuilder{}).
		SetTargets(protorecord.BuildRepeatedMessage((&model_analysis_pb.ConfiguredQueryTargetListBuilder{}).
			SetLeaf((&model_analysis_pb.ConfiguredQueryTargetBuilder{}).
				SetLabel("@@main+//:x").
				SetKind("source file").
				SetConfiguration("none").Build()).Build())).
		SetFiles(protorecord.BuildRepeatedMessage((&model_analysis_pb.ConfiguredQueryFilePathListBuilder{}).
			SetLeaf((&wellknown.StringValueBuilder{}).SetValue(filePath).Build()).Build())), value.Message)
}
