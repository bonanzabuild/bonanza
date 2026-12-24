package build

import (
	"fmt"
	"slices"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// repoStrategy holds the repo platforms on which module extensions and
// repository rules are evaluated, as provided through --repo_strategy.
type repoStrategy struct {
	// The name of the repo platform on which module extensions and
	// repository rules are evaluated. If nil, no default is set.
	defaultRepoPlatformName *path.Component
}

// getRepoStrategy converts the values of --repo_strategy, of shape
// <platform>, to the repo platform on which module extensions and
// repository rules are evaluated.
//
// Like for Bazel's --strategy, the last value wins, and repo platforms
// that are not declared are rejected. Unless a value is provided, there
// is no default.
func getRepoStrategy(flags []string, repoPlatforms []repoPlatform) (repoStrategy, error) {
	repoPlatformNames := make([]path.Component, 0, len(repoPlatforms))
	for _, repoPlatform := range repoPlatforms {
		repoPlatformNames = append(repoPlatformNames, repoPlatform.name)
	}

	var strategy repoStrategy
	for _, flag := range flags {
		repoPlatformName, ok := path.NewComponent(flag)
		if !ok || !slices.Contains(repoPlatformNames, repoPlatformName) {
			return repoStrategy{}, fmt.Errorf("--repo_strategy=%s: repo platform %#v is not declared through --repo_platform, which declares %q", flag, flag, repoPlatformNames)
		}
		strategy.defaultRepoPlatformName = &repoPlatformName
	}
	return strategy, nil
}
