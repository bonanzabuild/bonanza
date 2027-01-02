package arguments

import (
	"runtime"
	"strings"

	"github.com/buildbarn/bb-storage/pkg/filesystem"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/buildbarn/bb-storage/pkg/util"
)

// Parse command line arguments in a way that is consistent with how
// Bazel parses them. In the process, load bazelrc files and apply any
// relevant options listed in those files as well.
//
// Flags taking paths may start with "%workspace%", which is replaced by
// the path of the workspace. If the workspace path is nil, such flags
// are cleared, so that their defaults don't cause commands that can run
// outside of a workspace to fail.
//
// If --announce_rc is set, messages describing the options that were
// obtained from bazelrc files are returned as well.
func Parse(args []string, rootDirectory filesystem.Directory, pathFormat path.Format, workspacePath, homeDirectoryPath, workingDirectoryPath path.Parser) (Command, []string, error) {
	startupFlags, argsParsed, err := ParseStartupFlags(args)
	if err != nil {
		return nil, nil, err
	}
	args = args[argsParsed:]

	bazelRCPaths, err := GetBazelRCPaths(startupFlags, pathFormat, workspacePath, homeDirectoryPath, workingDirectoryPath)
	if err != nil {
		return nil, nil, err
	}

	configurationDirectives, err := ParseBazelRCFiles(bazelRCPaths, rootDirectory, pathFormat, workspacePath, workingDirectoryPath)
	if err != nil {
		return nil, nil, err
	}

	cmd, rcFileNotes, err := ParseCommandAndArguments(configurationDirectives, GetHostPlatformName(), args)
	if err != nil {
		return nil, nil, err
	}
	workspacePathValue, err := getWorkspacePathString(pathFormat, workspacePath)
	if err != nil {
		return nil, nil, err
	}
	expandWorkspaceInPathFlags(cmd.(assignableCommand), workspacePathValue)
	return cmd, rcFileNotes, nil
}

// workspacePathPlaceholder is the prefix that paths may have to
// indicate that they are relative to the root of the workspace.
const workspacePathPlaceholder = "%workspace%"

// getWorkspacePathString converts the path of the workspace to a
// string, so that it can be substituted into paths starting with
// "%workspace%". Nil is returned if the workspace path is nil.
func getWorkspacePathString(pathFormat path.Format, workspacePath path.Parser) (*string, error) {
	if workspacePath == nil {
		return nil, nil
	}
	workspacePathBuilder, scopeWalker := path.RootBuilder.Join(path.NewAbsoluteScopeWalker(path.VoidComponentWalker))
	if err := path.Resolve(workspacePath, scopeWalker); err != nil {
		return nil, util.StatusWrap(err, "Failed to resolve workspace path")
	}
	workspacePathStr, err := pathFormat.GetString(workspacePathBuilder)
	if err != nil {
		return nil, util.StatusWrap(err, "Failed to resolve workspace path")
	}
	return &workspacePathStr, nil
}

// expandWorkspaceInPath replaces a leading "%workspace%" in a path by
// the path of the workspace. False is returned if the path is relative
// to the workspace, while the workspace path is nil.
func expandWorkspaceInPath(value string, workspacePath *string) (string, bool) {
	remainder, ok := strings.CutPrefix(value, workspacePathPlaceholder)
	if !ok {
		return value, true
	}
	if workspacePath == nil {
		return "", false
	}
	return *workspacePath + remainder, true
}

// expandWorkspaceInPathFlag replaces a leading "%workspace%" in the
// value of a flag taking a path by the path of the workspace. If the
// workspace path is nil, the value is cleared.
func expandWorkspaceInPathFlag(value, workspacePath *string) {
	*value, _ = expandWorkspaceInPath(*value, workspacePath)
}

// expandWorkspaceInKeyedPathListFlag replaces a leading "%workspace%" in
// the paths of a flag whose values have the form <key>=<path>. If the
// workspace path is nil, values having such paths are removed.
func expandWorkspaceInKeyedPathListFlag(values *[]string, workspacePath *string) {
	expandedValues := (*values)[:0]
	for _, value := range *values {
		if key, path, ok := strings.Cut(value, "="); ok {
			expandedPath, ok := expandWorkspaceInPath(path, workspacePath)
			if !ok {
				continue
			}
			value = key + "=" + expandedPath
		}
		expandedValues = append(expandedValues, value)
	}
	*values = expandedValues
}

// GetHostPlatformName returns the name of the host operating system,
// using the same identifiers that Bazel uses for the purpose of
// --enable_platform_specific_config. An empty string is returned if
// the operating system is not known to Bazel.
func GetHostPlatformName() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "freebsd", "linux", "openbsd", "windows":
		return runtime.GOOS
	default:
		return ""
	}
}
