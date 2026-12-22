package analysis_test

import (
	"testing"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestStableInputRootPath(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	t.Run("MissingDependency", func(t *testing.T) {
		// It should not be assumed that there are no workers
		// before the repo platform is available. All other
		// dependencies should be requested at the same time.
		e := NewMockStableInputRootPathEnvironmentForTesting(ctrl)
		e.EXPECT().GetRegisteredRepoPlatformValue(eqKey((&model_analysis_pb.RegisteredRepoPlatform_KeyBuilder{}).SetName("linux")))
		e.EXPECT().GetActionEncodersObject(gomock.Any())
		e.EXPECT().GetDirectoryCreationParametersValue(gomock.Any())
		e.EXPECT().GetDirectoryAccessParametersObject(gomock.Any())
		e.EXPECT().GetFileCreationParametersValue(gomock.Any())
		e.EXPECT().GetFileAccessParametersObject(gomock.Any())
		_, err := bct.computer.ComputeStableInputRootPathValue(
			ctx,
			testBuilderView[model_analysis_pb.StableInputRootPath_KeyView](
				(&model_analysis_pb.StableInputRootPath_KeyBuilder{}).SetRepoPlatformName("linux"),
			),
			e,
		)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("NoWorkers", func(t *testing.T) {
		// As there are no workers to ask, a fixed path should
		// be returned, without requesting anything that is
		// needed to run a command.
		e := NewMockStableInputRootPathEnvironmentForTesting(ctrl)
		e.EXPECT().GetRegisteredRepoPlatformValue(eqKey((&model_analysis_pb.RegisteredRepoPlatform_KeyBuilder{}).SetName("no workers"))).
			Return(newBuilderView[model_analysis_pb.RegisteredRepoPlatform_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RegisteredRepoPlatform_ValueBuilder {
				return (&model_analysis_pb.RegisteredRepoPlatform_ValueBuilder{}).SetRepoPlatform(
					(&model_analysis_pb.RepoPlatformBuilder{}).SetName("no workers").Build(),
				)
			}))
		value, err := bct.computer.ComputeStableInputRootPathValue(
			ctx,
			testBuilderView[model_analysis_pb.StableInputRootPath_KeyView](
				(&model_analysis_pb.StableInputRootPath_KeyBuilder{}).SetRepoPlatformName("no workers"),
			),
			e,
		)
		require.NoError(t, err)
		requireEqualPatchedBuilders(t, func(*model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.StableInputRootPath_ValueBuilder {
			return (&model_analysis_pb.StableInputRootPath_ValueBuilder{}).SetInputRootPath("/input_root")
		}, value)
	})
}
