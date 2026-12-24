package build

import (
	"testing"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

func TestGetRepoStrategy(t *testing.T) {
	repoPlatforms := []repoPlatform{{name: path.MustNewComponent("linux")}, {name: path.MustNewComponent("macos")}, {name: path.MustNewComponent("windows host")}}
	macOS := path.MustNewComponent("macos")

	t.Run("NoFlags", func(t *testing.T) {
		// There is no default, not even if a repo platform
		// named "default" is declared.
		for _, repoPlatforms := range [][]repoPlatform{nil, repoPlatforms, {{name: path.MustNewComponent("default")}}} {
			strategy, err := getRepoStrategy(nil, repoPlatforms)
			require.NoError(t, err)
			require.Equal(t, repoStrategy{}, strategy)
		}
	})

	t.Run("Default", func(t *testing.T) {
		// Like Bazel's --strategy, the last value wins.
		for _, flags := range [][]string{
			{"macos"},
			{"linux", "macos"},
		} {
			strategy, err := getRepoStrategy(flags, repoPlatforms)
			require.NoError(t, err)
			require.Equal(t, repoStrategy{defaultRepoPlatformName: &macOS}, strategy)
		}
	})

	t.Run("RepoPlatformNotDeclared", func(t *testing.T) {
		// Like Bazel, which rejects unknown strategies. "default"
		// has no special meaning either.
		for _, testCase := range []struct {
			flag          string
			repoPlatforms []repoPlatform
			err           string
		}{
			{"freebsd", repoPlatforms, "--repo_strategy=freebsd: repo platform \"freebsd\" is not declared through --repo_platform, which declares [\"linux\" \"macos\" \"windows host\"]"},
			{"default", nil, "--repo_strategy=default: repo platform \"default\" is not declared through --repo_platform, which declares []"},
			// Unlike Bazel, a single repo platform is provided.
			{"linux,macos", repoPlatforms, "--repo_strategy=linux,macos: repo platform \"linux,macos\" is not declared through --repo_platform, which declares [\"linux\" \"macos\" \"windows host\"]"},
			// Names that are not pathname components can't
			// be declared.
			{"", repoPlatforms, "--repo_strategy=: repo platform \"\" is not declared through --repo_platform, which declares [\"linux\" \"macos\" \"windows host\"]"},
		} {
			_, err := getRepoStrategy([]string{testCase.flag}, testCase.repoPlatforms)
			require.EqualError(t, err, testCase.err)
		}
	})
}
