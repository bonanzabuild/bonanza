package build

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetRepoStrategy(t *testing.T) {
	repoPlatforms := []repoPlatform{{name: "linux"}, {name: "macos"}, {name: "no workers"}}

	t.Run("NoFlags", func(t *testing.T) {
		// The repo platform named "default" should be used,
		// even if it is not declared, so that builds that don't
		// need a repo platform don't need to declare one.
		for _, repoPlatforms := range [][]repoPlatform{nil, repoPlatforms, {{name: "default"}}} {
			strategy, err := getRepoStrategy(nil, repoPlatforms)
			require.NoError(t, err)
			require.Equal(t, repoStrategy{defaultRepoPlatformName: "default"}, strategy)
		}
	})

	t.Run("Default", func(t *testing.T) {
		// Values without a rule set the default. Like Bazel,
		// values starting with "=" don't have a rule either.
		for _, flags := range [][]string{
			{"macos"},
			{"linux", "macos"},
			{"=macos"},
		} {
			strategy, err := getRepoStrategy(flags, repoPlatforms)
			require.NoError(t, err)
			require.Equal(t, repoStrategy{defaultRepoPlatformName: "macos"}, strategy)
		}
	})

	t.Run("Rules", func(t *testing.T) {
		// Entries are sorted by rule. Canonical Starlark
		// identifiers are normalized, so that they match the
		// ones used by the build.
		strategy, err := getRepoStrategy([]string{
			"macos",
			"http_archive=no workers",
			"git_repository=linux",
			"_impl=macos",
			"@@rules_foo+//pkg:pkg%git_repository=macos",
		}, repoPlatforms)
		require.NoError(t, err)
		require.Equal(t, repoStrategy{
			defaultRepoPlatformName: "macos",
			entries: []repoStrategyEntry{
				{rule: "@@rules_foo+//pkg%git_repository", repoPlatformName: "macos"},
				{rule: "_impl", repoPlatformName: "macos"},
				{rule: "git_repository", repoPlatformName: "linux"},
				{rule: "http_archive", repoPlatformName: "no workers"},
			},
		}, strategy)
	})

	t.Run("LastWins", func(t *testing.T) {
		// Like Bazel's --strategy, the last value that is
		// provided for a rule wins. Entries for names and for
		// canonical Starlark identifiers are independent.
		strategy, err := getRepoStrategy([]string{
			"git_repository=linux",
			"http_archive=linux",
			"git_repository=no workers",
			"@@rules_foo+//pkg:pkg%git_repository=macos",
			"@@rules_foo+//pkg%git_repository=linux",
			"git_repository=macos",
		}, repoPlatforms)
		require.NoError(t, err)
		require.Equal(t, repoStrategy{
			defaultRepoPlatformName: "default",
			entries: []repoStrategyEntry{
				{rule: "@@rules_foo+//pkg%git_repository", repoPlatformName: "linux"},
				{rule: "git_repository", repoPlatformName: "macos"},
				{rule: "http_archive", repoPlatformName: "linux"},
			},
		}, strategy)
	})

	t.Run("RepoPlatformNotDeclared", func(t *testing.T) {
		// Like Bazel, which rejects unknown strategies. This
		// also applies to "default" if it is provided explicitly.
		for _, testCase := range []struct {
			flag          string
			repoPlatforms []repoPlatform
			err           string
		}{
			{"git_repository=freebsd", repoPlatforms, "--repo_strategy=git_repository=freebsd: repo platform \"freebsd\" is not declared through --repo_platform_exec_pkix_public_key, which declares [\"linux\" \"macos\" \"no workers\"]"},
			{"freebsd", repoPlatforms, "--repo_strategy=freebsd: repo platform \"freebsd\" is not declared through --repo_platform_exec_pkix_public_key, which declares [\"linux\" \"macos\" \"no workers\"]"},
			{"default", nil, "--repo_strategy=default: repo platform \"default\" is not declared through --repo_platform_exec_pkix_public_key, which declares []"},
			// Like Bazel, values are split at the first "=".
			{"git_repository=linux=macos", repoPlatforms, "--repo_strategy=git_repository=linux=macos: repo platform \"linux=macos\" is not declared through --repo_platform_exec_pkix_public_key, which declares [\"linux\" \"macos\" \"no workers\"]"},
			// Unlike Bazel, a single repo platform is provided.
			{"git_repository=linux,macos", repoPlatforms, "--repo_strategy=git_repository=linux,macos: repo platform \"linux,macos\" is not declared through --repo_platform_exec_pkix_public_key, which declares [\"linux\" \"macos\" \"no workers\"]"},
		} {
			_, err := getRepoStrategy([]string{testCase.flag}, testCase.repoPlatforms)
			require.EqualError(t, err, testCase.err)
		}
	})

	t.Run("InvalidRule", func(t *testing.T) {
		// Labels need to be canonical, as the client can't
		// resolve apparent ones.
		for _, rule := range []string{
			"git-repository",
			"//tools/build_defs/repo:git.bzl%git_repository",
			"@bazel_tools//tools/build_defs/repo:git.bzl%git_repository",
			"@@bazel_tools+//tools/build_defs/repo:git.bzl",
		} {
			_, err := getRepoStrategy([]string{rule + "=linux"}, repoPlatforms)
			require.ErrorContains(t, err, "is neither the name nor the canonical Starlark identifier of a module extension or repository rule", rule)
		}
	})
}
