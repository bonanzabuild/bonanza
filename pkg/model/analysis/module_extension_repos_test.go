package analysis_test

import (
	"testing"

	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestModuleExtensionRepos(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	t.Run("MissingStarlarkValueEncoders", func(t *testing.T) {
		// Evaluation should be restarted if the encoders are
		// missing, while the other parameters are available.
		e := NewMockModuleExtensionReposEnvironmentForTesting(ctrl)
		e.EXPECT().GetAnalysisEncodersObject(gomock.Any()).Return(bct.newAnalysisEncoders(), true)
		e.EXPECT().GetStarlarkValueEncodersObject(gomock.Any()).Return(nil, false).MinTimes(1)
		e.EXPECT().GetFileCreationParametersObject(gomock.Any()).Return(nil, true)

		_, err := bct.computer.ComputeModuleExtensionReposValue(
			ctx,
			testBuilderView[model_analysis_pb.ModuleExtensionRepos_KeyView]((&model_analysis_pb.ModuleExtensionRepos_KeyBuilder{}).
				SetModuleExtension("rules_foo++abcdef+ext")),
			e,
		)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})
}
