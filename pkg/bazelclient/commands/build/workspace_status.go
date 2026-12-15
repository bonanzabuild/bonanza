package build

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

type evaluateOptions struct {
	embedLabel             string
	workspaceStatusCommand string
}

// currentWorkspaceStatus constructs the contents of the stable and
// volatile workspace status files. It runs --workspace_status_command,
// if set, from the root of the workspace.
func currentWorkspaceStatus(ctx context.Context, workspacePath path.Parser, opts evaluateOptions) (string, string, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return "", "", fmt.Errorf("failed to obtain hostname: %w", err)
	}
	currentUser, err := user.Current()
	if err != nil {
		return "", "", fmt.Errorf("failed to obtain username: %w", err)
	}
	commandOutput := ""
	if opts.workspaceStatusCommand != "" {
		workspaceDirectory, err := getWorkspacePathString(workspacePath)
		if err != nil {
			return "", "", fmt.Errorf("failed to resolve workspace path: %w", err)
		}
		commandOutput, err = runWorkspaceStatusCommand(ctx, workspaceDirectory, opts.workspaceStatusCommand)
		if err != nil {
			return "", "", err
		}
	}
	return formatWorkspaceStatus(commandOutput, opts.embedLabel, time.Now(), hostname, currentUser.Username)
}

func getWorkspacePathString(workspacePath path.Parser) (string, error) {
	workspacePathBuilder, scopeWalker := path.EmptyBuilder.Join(path.NewAbsoluteScopeWalker(path.VoidComponentWalker))
	if err := path.Resolve(workspacePath, scopeWalker); err != nil {
		return "", err
	}
	return path.LocalFormat.GetString(workspacePathBuilder)
}

func runWorkspaceStatusCommand(ctx context.Context, workspaceDirectory, statusCommand string) (string, error) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/c", statusCommand)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", statusCommand)
	}
	cmd.Dir = workspaceDirectory
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		if stderrText := strings.TrimSpace(stderr.String()); stderrText != "" {
			return "", fmt.Errorf("--workspace_status_command %#v failed: %w: %s", statusCommand, err, stderrText)
		}
		return "", fmt.Errorf("--workspace_status_command %#v failed: %w", statusCommand, err)
	}
	return string(output), nil
}

// formatWorkspaceStatus parses the output of --workspace_status_command
// and combines it with the default workspace status keys, returning the
// contents of the stable and volatile status files. Each file contains
// one "KEY VALUE" line per key, sorted by key.
func formatWorkspaceStatus(commandOutput, embedLabel string, now time.Time, hostname, username string) (string, string, error) {
	if err := validateEmbedLabel(embedLabel); err != nil {
		return "", "", err
	}
	stable := map[string]string{
		"BUILD_EMBED_LABEL": embedLabel,
		"BUILD_HOST":        hostname,
		"BUILD_USER":        username,
	}
	volatile := map[string]string{
		"BUILD_TIMESTAMP": fmt.Sprintf("%d", now.Unix()),
		"FORMATTED_DATE":  now.UTC().Format("2006 Jan 02 15 04 05 Mon"),
	}

	seen := map[string]struct{}{}
	for _, line := range strings.Split(commandOutput, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		key, value, found := strings.Cut(line, " ")
		if !found {
			value = ""
		}
		if !isValidWorkspaceStatusKey(key) {
			return "", "", fmt.Errorf("invalid workspace status key %#v", key)
		}
		if _, ok := seen[key]; ok {
			return "", "", fmt.Errorf("duplicate workspace status key %#v", key)
		}
		seen[key] = struct{}{}
		if strings.HasPrefix(key, "STABLE_") || key == "BUILD_EMBED_LABEL" || key == "BUILD_HOST" || key == "BUILD_USER" {
			stable[key] = value
		} else {
			volatile[key] = value
		}
	}
	return formatWorkspaceStatusFile(stable), formatWorkspaceStatusFile(volatile), nil
}

func validateEmbedLabel(embedLabel string) error {
	for i := 0; i < len(embedLabel); i++ {
		if c := embedLabel[i]; c < 0x20 || c == 0x7f {
			return fmt.Errorf("--embed_label must not contain control characters")
		}
	}
	return nil
}

func isValidWorkspaceStatusKey(key string) bool {
	if key == "" {
		return false
	}
	for i := 0; i < len(key); i++ {
		if c := key[i]; (c < 'A' || c > 'Z') && c != '_' {
			return false
		}
	}
	return true
}

func formatWorkspaceStatusFile(values map[string]string) string {
	var b strings.Builder
	for _, key := range slices.Sorted(maps.Keys(values)) {
		b.WriteString(key)
		b.WriteByte(' ')
		b.WriteString(values[key])
		b.WriteByte('\n')
	}
	return b.String()
}
