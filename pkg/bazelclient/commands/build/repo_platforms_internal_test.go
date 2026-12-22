package build

import (
	"encoding/base64"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGetRepoPlatforms(t *testing.T) {
	key := func(s string) string {
		return base64.StdEncoding.EncodeToString([]byte(s))
	}

	noVariables := map[string]string{}
	lookupEnv := func(name string) (string, bool) {
		value, ok := map[string]string{"CLIENT": "from client"}[name]
		return value, ok
	}

	t.Run("NoFlags", func(t *testing.T) {
		// No repo platforms are built in.
		platforms, err := getRepoPlatforms(repoPlatformFlags{}, map[string]string{"A": "1"}, lookupEnv)
		require.NoError(t, err)
		require.Empty(t, platforms)
	})

	t.Run("Declared", func(t *testing.T) {
		// Repo platforms are returned sorted by name. Keys may
		// contain "=", as names can't. If the key is empty, the
		// repo platform has no workers. Names may be any
		// pathname component.
		platforms, err := getRepoPlatforms(repoPlatformFlags{
			execPKIXPublicKeys: []string{"macos=" + key("macos key!"), "linux=" + key("linux key"), "none=", "empty host+="},
			osArch:             []string{"linux=amd64", "macos=aarch64", "empty host+=riscv64"},
			osName:             []string{"linux=linux", "macos=mac os x"},
		}, noVariables, lookupEnv)
		require.NoError(t, err)
		require.Equal(t, []repoPlatform{
			{name: "empty host+", execPKIXPublicKey: []byte{}, osArch: "riscv64", environment: noVariables},
			{name: "linux", execPKIXPublicKey: []byte("linux key"), osArch: "amd64", osName: "linux", environment: noVariables},
			{name: "macos", execPKIXPublicKey: []byte("macos key!"), osArch: "aarch64", osName: "mac os x", environment: noVariables},
			{name: "none", execPKIXPublicKey: []byte{}, environment: noVariables},
		}, platforms)
	})

	t.Run("LastWins", func(t *testing.T) {
		platforms, err := getRepoPlatforms(repoPlatformFlags{
			execPKIXPublicKeys: []string{"macos=" + key("old"), "linux=" + key("old"), "macos=" + key("new"), "linux="},
			osArch:             []string{"linux=x86", "linux=amd64", "macos=amd64", "macos=aarch64"},
			osName:             []string{"linux=freebsd", "linux=linux"},
		}, noVariables, lookupEnv)
		require.NoError(t, err)
		require.Equal(t, []repoPlatform{
			{name: "linux", execPKIXPublicKey: []byte{}, osArch: "amd64", osName: "linux", environment: noVariables},
			{name: "macos", execPKIXPublicKey: []byte("new"), osArch: "aarch64", environment: noVariables},
		}, platforms)
	})

	t.Run("Environment", func(t *testing.T) {
		// Variables of --repo_env should be propagated to all
		// repo platforms. The ones of --repo_platform_env only
		// apply to a single one, and take precedence. Without a
		// value, they are obtained from the client, and ignored
		// if not set.
		repoEnvironment := map[string]string{"PATH": "/usr/bin", "UNSET": "global", "CLIENT": "global"}
		platforms, err := getRepoPlatforms(repoPlatformFlags{
			execPKIXPublicKeys: []string{"linux=" + key("linux key"), "none=", "windows="},
			environment: []string{
				"windows=PATH=C:\\Old",
				"windows=PATH=C:\\Windows;C:\\a=b",
				"windows=CLIENT",
				"windows=UNSET",
				"windows=EMPTY=",
				"none=EXTRA=1",
			},
		}, repoEnvironment, lookupEnv)
		require.NoError(t, err)
		require.Equal(t, []repoPlatform{
			{
				name:              "linux",
				execPKIXPublicKey: []byte("linux key"),
				environment:       map[string]string{"PATH": "/usr/bin", "UNSET": "global", "CLIENT": "global"},
			},
			{
				name:              "none",
				execPKIXPublicKey: []byte{},
				environment:       map[string]string{"PATH": "/usr/bin", "UNSET": "global", "CLIENT": "global", "EXTRA": "1"},
			},
			{
				name:              "windows",
				execPKIXPublicKey: []byte{},
				environment:       map[string]string{"PATH": "C:\\Windows;C:\\a=b", "UNSET": "global", "CLIENT": "from client", "EMPTY": ""},
			},
		}, platforms)
		require.Equal(t, map[string]string{"PATH": "/usr/bin", "UNSET": "global", "CLIENT": "global"}, repoEnvironment)
	})

	t.Run("Invalid", func(t *testing.T) {
		for _, testCase := range []struct {
			flags repoPlatformFlags
			err   string
		}{
			{repoPlatformFlags{execPKIXPublicKeys: []string{"macos"}}, "--repo_platform_exec_pkix_public_key=macos is not of shape <name>=<value>"},
			{repoPlatformFlags{execPKIXPublicKeys: []string{"macos=???"}}, "--repo_platform_exec_pkix_public_key=macos=???: failed to base64 decode PKIX public key: illegal base64 data at input byte 0"},
			{repoPlatformFlags{execPKIXPublicKeys: []string{"mac/os=" + key("k")}}, "--repo_platform_exec_pkix_public_key=mac/os=aw==: repo platform name \"mac/os\" is not a valid pathname component"},
			// Only the public key declares a repo platform, so
			// that a typo in its name doesn't yield one that
			// has no workers.
			{
				repoPlatformFlags{execPKIXPublicKeys: []string{"linx=" + key("k")}, osName: []string{"linux=linux"}},
				"--repo_platform_os_name=linux=linux: repo platform \"linux\" is not declared; use --repo_platform_exec_pkix_public_key=linux=<key> to declare it",
			},
			{repoPlatformFlags{osArch: []string{"linux=amd64"}}, "--repo_platform_os_arch=linux=amd64: repo platform \"linux\" is not declared; use --repo_platform_exec_pkix_public_key=linux=<key> to declare it"},
			{repoPlatformFlags{environment: []string{"linux=PATH=/bin"}}, "--repo_platform_env=linux=PATH=/bin: repo platform \"linux\" is not declared; use --repo_platform_exec_pkix_public_key=linux=<key> to declare it"},
			{repoPlatformFlags{execPKIXPublicKeys: []string{"linux="}, environment: []string{"linux==1"}}, "--repo_platform_env=linux==1: environment variable name of \"=1\" is empty"},
			{repoPlatformFlags{osName: []string{"linux"}}, "--repo_platform_os_name=linux is not of shape <name>=<value>"},
			{repoPlatformFlags{osName: []string{"=linux"}}, "--repo_platform_os_name==linux: repo platform name \"\" is not a valid pathname component"},
			{repoPlatformFlags{osArch: []string{".=amd64"}}, "--repo_platform_os_arch=.=amd64: repo platform name \".\" is not a valid pathname component"},
			{repoPlatformFlags{osArch: []string{"..=amd64"}}, "--repo_platform_os_arch=..=amd64: repo platform name \"..\" is not a valid pathname component"},
		} {
			_, err := getRepoPlatforms(testCase.flags, noVariables, lookupEnv)
			require.EqualError(t, err, testCase.err)
		}
	})
}
