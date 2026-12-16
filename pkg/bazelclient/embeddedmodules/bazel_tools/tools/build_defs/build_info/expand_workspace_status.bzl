"""Utility function for embedding the workspace status into a template."""

# Only uses shell builtins, so that the action does not depend on any
# tools being present on the execution platform.
_PROLOGUE = """
set -eu
status_file="$1"
template="$2"
output="$3"

# Print the value of a key, using the second argument if it is absent.
get() {
  local key value
  while IFS=" " read -r key value; do
    if [ "$key" = "$1" ]; then
      printf "%s" "$value"
      return
    fi
  done < "$status_file"
  if [ $# -lt 2 ]; then
    echo "Key $1 is missing from the workspace status file" >&2
    return 1
  fi
  printf "%s" "$2"
}

# Replace all occurrences of a placeholder in the template.
contents="$(<"$template")"
substitute() {
  local result=""
  while [[ "$contents" == *"$1"* ]]; do
    result+="${contents%%"$1"*}$2"
    contents="${contents#*"$1"}"
  done
  contents="$result$contents"
}
"""

_EPILOGUE = """
printf "%s\\n" "$contents" > "$output"
"""

def expand_workspace_status(actions, status_file, template, output, command):
    """Expands a template using values stored in a workspace status file.

    Bazel has its own rules use ctx.actions.transform_info_file() and
    ctx.actions.transform_version_file(), which are private and call
    into Starlark code during execution. Unlike Bazel, write the
    transformation in shell. Performing it in Starlark during analysis would require
    targets to be reanalyzed every time the workspace status changes.

    Args:
        actions: ctx.actions.
        status_file: Either ctx.info_file or ctx.version_file.
        template: The template to expand.
        output: The file to create.
        command: Shell commands that call "substitute PLACEHOLDER VALUE".
            Values can be obtained by calling "get KEY [DEFAULT]".
    """
    actions.run_shell(
        command = _PROLOGUE + command + _EPILOGUE,
        arguments = [status_file.path, template.path, output.path],
        inputs = [status_file, template],
        outputs = [output],
    )
