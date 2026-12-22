package build

import (
	"encoding/base64"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// repoPlatform holds the properties of a repo platform, as provided
// through the --repo_platform_* flags.
type repoPlatform struct {
	name              string
	execPKIXPublicKey []byte
	osArch            string
	osName            string
	environment       map[string]string
}

// repoPlatformFlags holds the values of all flags that declare repo
// platforms and set their properties. All of them are of shape
// <name>=<value>. For --repo_platform_env, the value is of shape
// <variable>[=<value>].
type repoPlatformFlags struct {
	execPKIXPublicKeys []string // --repo_platform_exec_pkix_public_key
	osArch             []string // --repo_platform_os_arch
	osName             []string // --repo_platform_os_name
	environment        []string // --repo_platform_env
}

// getRepoPlatforms converts the values of the --repo_platform_* flags
// to a list of repo platforms that is sorted by name. A repo platform
// is declared by --repo_platform_exec_pkix_public_key, whose key may be
// empty if the repo platform has no workers. None are built in.
//
// The other flags can't declare repo platforms. A typo in a name would
// otherwise yield a repo platform that silently has no workers.
//
// Names of repo platforms are used as pathname components, as files
// captured from a repo platform are placed in a directory named after
// it.
//
// If a property of a repo platform is provided multiple times, the
// last value wins.
//
// The environment variables provided through --repo_env are propagated
// to all repo platforms. The ones provided through --repo_platform_env
// take precedence.
func getRepoPlatforms(flags repoPlatformFlags, repoEnvironment map[string]string, lookupEnv func(string) (string, bool)) ([]repoPlatform, error) {
	const declaringFlagName = "repo_platform_exec_pkix_public_key"
	platforms := map[string]*repoPlatform{}
	for _, property := range []struct {
		flagName string
		flags    []string
		set      func(platform *repoPlatform, value string) error
	}{
		{
			declaringFlagName,
			flags.execPKIXPublicKeys,
			func(platform *repoPlatform, value string) (err error) {
				if platform.execPKIXPublicKey, err = base64.StdEncoding.DecodeString(value); err != nil {
					return fmt.Errorf("failed to base64 decode PKIX public key: %w", err)
				}
				return nil
			},
		},
		{
			"repo_platform_os_arch",
			flags.osArch,
			func(platform *repoPlatform, value string) error {
				platform.osArch = value
				return nil
			},
		},
		{
			"repo_platform_os_name",
			flags.osName,
			func(platform *repoPlatform, value string) error {
				platform.osName = value
				return nil
			},
		},
		{
			"repo_platform_env",
			flags.environment,
			func(platform *repoPlatform, value string) error {
				environment, err := getRepoEnvironment([]string{value}, lookupEnv)
				if err != nil {
					return err
				}
				maps.Copy(platform.environment, environment)
				return nil
			},
		},
	} {
		for _, flag := range property.flags {
			// Split at the first "=", as keys may contain "="
			// due to base64 padding.
			name, value, ok := strings.Cut(flag, "=")
			if !ok {
				return nil, fmt.Errorf("--%s=%s is not of shape <name>=<value>", property.flagName, flag)
			}
			if _, ok := path.NewComponent(name); !ok {
				return nil, fmt.Errorf("--%s=%s: repo platform name %#v is not a valid pathname component", property.flagName, flag, name)
			}
			platform, ok := platforms[name]
			if !ok {
				if property.flagName != declaringFlagName {
					return nil, fmt.Errorf("--%s=%s: repo platform %#v is not declared; use --%s=%s=<key> to declare it", property.flagName, flag, name, declaringFlagName, name)
				}
				platform = &repoPlatform{
					name:        name,
					environment: maps.Clone(repoEnvironment),
				}
				platforms[name] = platform
			}
			if err := property.set(platform, value); err != nil {
				return nil, fmt.Errorf("--%s=%s: %w", property.flagName, flag, err)
			}
		}
	}

	sortedPlatforms := make([]repoPlatform, 0, len(platforms))
	for _, name := range slices.Sorted(maps.Keys(platforms)) {
		sortedPlatforms = append(sortedPlatforms, *platforms[name])
	}
	return sortedPlatforms, nil
}
