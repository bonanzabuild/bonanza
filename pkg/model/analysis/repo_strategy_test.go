package analysis_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_analysis "bonanza.build/pkg/model/analysis"
	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/evaluation"
	model_analysis_pb "bonanza.build/pkg/proto/model/analysis"

	"github.com/stretchr/testify/require"

	"go.uber.org/mock/gomock"
)

func TestRepoStrategy(t *testing.T) {
	ctrl, ctx := gomock.WithContext(t.Context(), t)
	bct := newBaseComputerTester(ctrl)

	// entries are pairs of the name of a module extension or
	// repository rule and the name of a repo platform, sorted by the
	// former.
	type entries [][2]string
	newBuildSpecificationValue := func(defaultRepoPlatformName string, es entries) model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree] {
		return newBuilderView[model_analysis_pb.BuildSpecification_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.BuildSpecification_ValueBuilder {
			built := make([]protorecord.Built[model_analysis_pb.BuildSpecification_Value_RepoStrategyEntryView], 0, len(es))
			for _, e := range es {
				built = append(built, (&model_analysis_pb.BuildSpecification_Value_RepoStrategyEntryBuilder{}).
					SetStarlarkIdentifier(e[0]).
					SetRepoPlatformName(e[1]).
					Build())
			}
			return (&model_analysis_pb.BuildSpecification_ValueBuilder{}).
				SetDefaultRepoPlatformName(defaultRepoPlatformName).
				SetRepoStrategyEntries(protorecord.BuildRepeatedMessage(built...))
		})
	}
	compute := func(buildSpecification model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree], starlarkIdentifier string) (model_analysis.PatchedRepoStrategyValue[model_core.CreatedObjectTree], error) {
		e := NewMockRepoStrategyEnvironmentForTesting(ctrl)
		e.EXPECT().GetBuildSpecificationValue(eqKey(&model_analysis_pb.BuildSpecification_KeyBuilder{})).Return(buildSpecification)
		return bct.computer.ComputeRepoStrategyValue(
			ctx,
			testBuilderView[model_analysis_pb.RepoStrategy_KeyView](
				(&model_analysis_pb.RepoStrategy_KeyBuilder{}).SetStarlarkIdentifier(starlarkIdentifier),
			),
			e,
		)
	}
	requireRepoPlatformName := func(t *testing.T, want string, got model_analysis.PatchedRepoStrategyValue[model_core.CreatedObjectTree], err error) {
		t.Helper()
		require.NoError(t, err)
		requireEqualPatchedBuilders(t, func(*model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.RepoStrategy_ValueBuilder {
			return (&model_analysis_pb.RepoStrategy_ValueBuilder{}).SetRepoPlatformName(want)
		}, got)
	}

	t.Run("MissingDependency", func(t *testing.T) {
		_, err := compute(model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree]{}, "git_repository")
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("Default", func(t *testing.T) {
		// Module extensions and repository rules for which no
		// entry is present are evaluated on the default.
		value, err := compute(newBuildSpecificationValue("default", nil), "git_repository")
		requireRepoPlatformName(t, "default", value, err)

		value, err = compute(newBuildSpecificationValue("macos", entries{
			{"http_archive", "linux"},
			{"new_git_repository", "linux"},
		}), "git_repository")
		requireRepoPlatformName(t, "macos", value, err)
	})

	t.Run("Entry", func(t *testing.T) {
		for starlarkIdentifier, want := range map[string]string{
			"git_repository": "linux",
			"go_deps":        "macos",
			// Names need to match in full.
			"new_git_repository": "default",
			"git":                "default",
		} {
			value, err := compute(newBuildSpecificationValue("default", entries{
				{"git_repository", "linux"},
				{"go_deps", "macos"},
			}), starlarkIdentifier)
			requireRepoPlatformName(t, want, value, err)
		}
	})

	t.Run("UnrelatedEntries", func(t *testing.T) {
		// Build specifications that only differ in the entries
		// of other repository rules should yield the same
		// value, so that repos remain cached when those change.
		for _, es := range []entries{
			{{"git_repository", "linux"}},
			{{"git_repository", "linux"}, {"http_archive", "macos"}},
			{{"_impl", "macos"}, {"git_repository", "linux"}},
		} {
			value, err := compute(newBuildSpecificationValue("default", es), "git_repository")
			requireRepoPlatformName(t, "linux", value, err)
		}
	})

	t.Run("NoDefault", func(t *testing.T) {
		_, err := compute(newBuildSpecificationValue("", nil), "git_repository")
		require.EqualError(t, err, "build specification does not provide a default repo platform name")
	})
}
