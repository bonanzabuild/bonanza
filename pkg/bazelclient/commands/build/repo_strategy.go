package build

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"bonanza.build/pkg/label"
)

// defaultRepoPlatformName is the name of the repo platform on which
// module extensions and repository rules are evaluated if
// --repo_strategy doesn't provide a default.
const defaultRepoPlatformName = "default"

// repoStrategy holds the repo platforms on which module extensions and
// repository rules are evaluated, as provided through --repo_strategy.
type repoStrategy struct {
	defaultRepoPlatformName string
	entries                 []repoStrategyEntry
}

type repoStrategyEntry struct {
	// The name or canonical Starlark identifier of the module
	// extension or repository rule.
	rule             string
	repoPlatformName string
}

// getRepoStrategy converts the values of --repo_strategy, of shape
// [<rule>=]<platform>, to a list of entries that is sorted by rule.
//
// Values are interpreted the way Bazel interprets the ones of
// --strategy: they are split at the first "=", and if a rule is
// provided multiple times, the last value wins. Rules that the build
// doesn't use are accepted, while repo platforms that are not declared
// are not.
//
// Unlike --strategy, a value without a rule sets the default, for
// which Bazel has --spawn_strategy, and a single repo platform is
// provided instead of a list.
//
// If no default is provided, defaultRepoPlatformName is used, even if
// no such repo platform is declared. This permits building without any
// repo platforms, as long as nothing needs one.
func getRepoStrategy(flags []string, repoPlatforms []repoPlatform) (repoStrategy, error) {
	repoPlatformNames := make([]string, 0, len(repoPlatforms))
	for _, repoPlatform := range repoPlatforms {
		repoPlatformNames = append(repoPlatformNames, repoPlatform.name)
	}

	strategy := repoStrategy{defaultRepoPlatformName: defaultRepoPlatformName}
	repoPlatformNamesByRule := map[string]string{}
	for _, flag := range flags {
		// Bazel treats values starting with "=" as ones that
		// don't have a key.
		separator := max(strings.IndexByte(flag, '='), 0)
		rule, repoPlatformName := flag[:separator], strings.TrimPrefix(flag[separator:], "=")
		if !slices.Contains(repoPlatformNames, repoPlatformName) {
			return repoStrategy{}, fmt.Errorf("--repo_strategy=%s: repo platform %#v is not declared through --repo_platform_exec_pkix_public_key, which declares %q", flag, repoPlatformName, repoPlatformNames)
		}
		if rule == "" {
			strategy.defaultRepoPlatformName = repoPlatformName
			continue
		}
		if _, err := label.NewStarlarkIdentifier(rule); err != nil {
			// Normalize canonical Starlark identifiers, so
			// that they match the ones used by the build.
			canonicalStarlarkIdentifier, err := label.NewCanonicalStarlarkIdentifier(rule)
			if err != nil {
				return repoStrategy{}, fmt.Errorf("--repo_strategy=%s: %#v is neither the name nor the canonical Starlark identifier of a module extension or repository rule", flag, rule)
			}
			rule = canonicalStarlarkIdentifier.String()
		}
		repoPlatformNamesByRule[rule] = repoPlatformName
	}

	for _, rule := range slices.Sorted(maps.Keys(repoPlatformNamesByRule)) {
		strategy.entries = append(strategy.entries, repoStrategyEntry{
			rule:             rule,
			repoPlatformName: repoPlatformNamesByRule[rule],
		})
	}
	return strategy, nil
}
