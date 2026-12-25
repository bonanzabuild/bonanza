package analysis_test

import (
	"testing"

	model_analysis "bonanza.build/pkg/model/analysis"
	model_command "bonanza.build/pkg/model/command"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"
	model_command_pb "bonanza.build/pkg/proto/model/command"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRepoPlatformEnvironmentVariables(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	// newLeaves creates a list of environment variables stored as
	// leaves, provided as alternating names and values.
	newLeaves := func(environment ...string) []*model_command_pb.EnvironmentVariableListBuilder {
		leaves := make([]*model_command_pb.EnvironmentVariableListBuilder, 0, len(environment)/2)
		for i := 0; i < len(environment); i += 2 {
			leaves = append(leaves, (&model_command_pb.EnvironmentVariableListBuilder{}).SetLeaf(
				(&model_command_pb.EnvironmentVariableBuilder{}).
					SetName(environment[i]).
					SetValue(model_command.NewPlainStringTemplate(environment[i+1])).
					Build(),
			))
		}
		return leaves
	}
	// newRepoPlatformValue creates the value of RegisteredRepoPlatform
	// for a repo platform having the provided environment variables.
	newRepoPlatformValue := func(environment []string) model_core.Message[model_analysis_pb.RegisteredRepoPlatform_ValueView, model_core.CreatedObjectTree] {
		return newBuilderView[model_analysis_pb.RegisteredRepoPlatform_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RegisteredRepoPlatform_ValueBuilder {
			return (&model_analysis_pb.RegisteredRepoPlatform_ValueBuilder{}).SetRepoPlatform(
				setTestMessages(
					(&model_analysis_pb.RepoPlatformBuilder{}).
						SetOperatingSystem(
							(&model_analysis_pb.RepoPlatform_OperatingSystemBuilder{}).
								SetArch("amd64").
								SetName("linux").
								Build(),
						),
					newLeaves(environment...),
					(*model_analysis_pb.RepoPlatformBuilder).SetEnvironmentVariables,
				).Build(),
			)
		})
	}
	newEnvironment := func(repoPlatformValue model_core.Message[model_analysis_pb.RegisteredRepoPlatform_ValueView, model_core.CreatedObjectTree]) *MockRepoPlatformEnvironmentVariablesEnvironmentForTesting {
		e := NewMockRepoPlatformEnvironmentVariablesEnvironmentForTesting(ctrl)
		e.EXPECT().GetRegisteredRepoPlatformValue(eqKey((&model_analysis_pb.RegisteredRepoPlatform_KeyBuilder{}).SetName("linux"))).
			Return(repoPlatformValue)
		return e
	}
	computeEnvironmentVariables := func(e *MockRepoPlatformEnvironmentVariablesEnvironmentForTesting) (model_analysis.PatchedRepoPlatformEnvironmentVariablesValue[model_core.CreatedObjectTree], error) {
		return bct.computer.ComputeRepoPlatformEnvironmentVariablesValue(
			ctx,
			testBuilderView[model_analysis_pb.RepoPlatformEnvironmentVariables_KeyView](
				(&model_analysis_pb.RepoPlatformEnvironmentVariables_KeyBuilder{}).SetRepoPlatformName("linux"),
			),
			e,
		)
	}
	// requireEnvironmentVariables requires that the value contains
	// the provided environment variables, provided as alternating
	// names and values.
	requireEnvironmentVariables := func(t *testing.T, got model_analysis.PatchedRepoPlatformEnvironmentVariablesValue[model_core.CreatedObjectTree], environment ...string) {
		t.Helper()
		requireEqualPatchedBuilders(t, func(*model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RepoPlatformEnvironmentVariables_ValueBuilder {
			return setTestMessages(
				&model_analysis_pb.RepoPlatformEnvironmentVariables_ValueBuilder{},
				newLeaves(environment...),
				(*model_analysis_pb.RepoPlatformEnvironmentVariables_ValueBuilder).SetEnvironmentVariables,
			)
		}, got)
	}

	t.Run("MissingRepoPlatform", func(t *testing.T) {
		e := newEnvironment(model_core.Message[model_analysis_pb.RegisteredRepoPlatform_ValueView, model_core.CreatedObjectTree]{})

		_, err := computeEnvironmentVariables(e)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("Success", func(t *testing.T) {
		// Only the environment variables of the repo platform
		// should be returned, without its other properties.
		e := newEnvironment(newRepoPlatformValue([]string{"HOME", "/root", "PATH", "/usr/bin:/bin"}))

		value, err := computeEnvironmentVariables(e)
		require.NoError(t, err)
		requireEnvironmentVariables(t, value, "HOME", "/root", "PATH", "/usr/bin:/bin")
	})
}
