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

	const (
		gitRepository    = "@@bazel_tools+//tools/build_defs/repo:git.bzl%git_repository"
		fooGitRepository = "@@rules_foo+//:repositories.bzl%git_repository"
	)

	// entries are pairs of the name or canonical Starlark identifier
	// of a module extension or repository rule and the name of a repo
	// platform, sorted by the former.
	type entries [][2]string
	newBuildSpecificationValue := func(defaultRepoPlatformName string, es entries) model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree] {
		return newBuilderView[model_analysis_pb.BuildSpecification_ValueView](func(patcher *model_core.ReferencePatcher[model_core.CreatedObjectTree]) *model_analysis_pb.BuildSpecification_ValueBuilder {
			built := make([]protorecord.Built[model_analysis_pb.BuildSpecification_Value_RepoStrategyEntryView], 0, len(es))
			for _, e := range es {
				built = append(built, (&model_analysis_pb.BuildSpecification_Value_RepoStrategyEntryBuilder{}).
					SetRule(e[0]).
					SetRepoPlatformName(e[1]).
					Build())
			}
			return (&model_analysis_pb.BuildSpecification_ValueBuilder{}).
				SetDefaultRepoPlatformName(defaultRepoPlatformName).
				SetRepoStrategyEntries(protorecord.BuildRepeatedMessage(built...))
		})
	}
	compute := func(buildSpecification model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree], canonicalStarlarkIdentifier string) (model_analysis.PatchedRepoStrategyValue[model_core.CreatedObjectTree], error) {
		e := NewMockRepoStrategyEnvironmentForTesting(ctrl)
		e.EXPECT().GetBuildSpecificationValue(eqKey(&model_analysis_pb.BuildSpecification_KeyBuilder{})).Return(buildSpecification)
		return bct.computer.ComputeRepoStrategyValue(
			ctx,
			testBuilderView[model_analysis_pb.RepoStrategy_KeyView](
				(&model_analysis_pb.RepoStrategy_KeyBuilder{}).SetCanonicalStarlarkIdentifier(canonicalStarlarkIdentifier),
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
		_, err := compute(model_core.Message[model_analysis_pb.BuildSpecification_ValueView, model_core.CreatedObjectTree]{}, gitRepository)
		require.Equal(t, evaluation.ErrMissingDependency, err)
	})

	t.Run("Default", func(t *testing.T) {
		// Module extensions and repository rules for which no
		// entry is present are evaluated on the default.
		value, err := compute(newBuildSpecificationValue("default", nil), gitRepository)
		requireRepoPlatformName(t, "default", value, err)

		value, err = compute(newBuildSpecificationValue("macos", entries{
			{"http_archive", "linux"},
			{"new_git_repository", "linux"},
		}), gitRepository)
		requireRepoPlatformName(t, "macos", value, err)
	})

	t.Run("Name", func(t *testing.T) {
		// An entry for a name applies to every module extension
		// and repository rule having that name, regardless of
		// the file that declares it.
		for canonicalStarlarkIdentifier, want := range map[string]string{
			gitRepository:                         "linux",
			fooGitRepository:                      "linux",
			"@@gazelle+//:extensions.bzl%go_deps": "macos",
			// Names need to match in full.
			"@@bazel_tools+//tools/build_defs/repo:git.bzl%new_git_repository": "default",
			"@@rules_foo+//:git_repository.bzl%git":                            "default",
		} {
			value, err := compute(newBuildSpecificationValue("default", entries{
				{"git_repository", "linux"},
				{"go_deps", "macos"},
			}), canonicalStarlarkIdentifier)
			requireRepoPlatformName(t, want, value, err)
		}
	})

	t.Run("CanonicalStarlarkIdentifier", func(t *testing.T) {
		// An entry for a canonical Starlark identifier should
		// take precedence over one for the name. It should not
		// apply to other repository rules having that name.
		value, err := compute(newBuildSpecificationValue("default", entries{
			{gitRepository, "macos"},
			{"git_repository", "linux"},
		}), gitRepository)
		requireRepoPlatformName(t, "macos", value, err)

		value, err = compute(newBuildSpecificationValue("default", entries{
			{gitRepository, "macos"},
			{"git_repository", "linux"},
		}), fooGitRepository)
		requireRepoPlatformName(t, "linux", value, err)

		value, err = compute(newBuildSpecificationValue("default", entries{
			{gitRepository, "macos"},
		}), fooGitRepository)
		requireRepoPlatformName(t, "default", value, err)
	})

	t.Run("UnrelatedEntries", func(t *testing.T) {
		// Build specifications that only differ in the entries
		// of other repository rules should yield the same
		// value, so that repos remain cached when those change.
		for _, es := range []entries{
			{{"git_repository", "linux"}},
			{{"git_repository", "linux"}, {"http_archive", "macos"}},
			{{"_impl", "macos"}, {"git_repository", "linux"}},
			{{fooGitRepository, "macos"}, {"git_repository", "linux"}},
		} {
			value, err := compute(newBuildSpecificationValue("default", es), gitRepository)
			requireRepoPlatformName(t, "linux", value, err)
		}
	})

	t.Run("NoDefault", func(t *testing.T) {
		_, err := compute(newBuildSpecificationValue("", nil), gitRepository)
		require.EqualError(t, err, "build specification does not provide a default repo platform name")
	})

	t.Run("InvalidCanonicalStarlarkIdentifier", func(t *testing.T) {
		_, err := compute(newBuildSpecificationValue("default", nil), "git_repository")
		require.ErrorContains(t, err, "invalid canonical Starlark identifier: ")
	})
}
