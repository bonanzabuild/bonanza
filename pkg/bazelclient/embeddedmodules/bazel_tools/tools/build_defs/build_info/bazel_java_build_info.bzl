# Copyright 2023 The Bazel Authors. All rights reserved.
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#    http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""A rule for getting transliterated build info files for Java."""

load(":expand_workspace_status.bzl", "expand_workspace_status")

# Colons in values of .properties files need to be escaped.
_ESCAPE = """
escape() {
  local value="$1" result=""
  while [[ "$value" == *:* ]]; do
    result+="${value%%:*}\\\\:"
    value="${value#*:}"
  done
  printf "%s" "$result$value"
}
"""

# FORMATTED_DATE should always be in "yyyy MMM d HH mm ss EEE" format.
# For example: 2023 Jul 26 01 58 54 Fri
_TRANSFORM_VERSION = _ESCAPE + """
timestamp="$(get BUILD_TIMESTAMP)"
date="$(get FORMATTED_DATE)"
set -f
set -- $date
if [ $# -ne 7 ]; then
  echo "Date string does not have a proper format: $date" >&2
  exit 1
fi
substitute "{build.time}" "$(escape "$7 $2 $3 $4:$5:$6 $1 ($timestamp)")"
substitute "{build.timestamp}" "$(escape "$timestamp")"
substitute "{build.timestamp.as.int}" "$(escape "$timestamp")"
"""

_TRANSFORM_INFO = _ESCAPE + """
substitute "{build.label}" "$(escape "$(get BUILD_EMBED_LABEL "")")"
"""

def _get_build_info_files(ctx, stamp):
    actions = ctx.actions
    outputs = []
    if stamp:
        version_file = actions.declare_file("volatile_file.properties")
        expand_workspace_status(
            actions,
            status_file = ctx.version_file,
            template = ctx.file._version_template,
            output = version_file,
            command = _TRANSFORM_VERSION,
        )
        info_file = actions.declare_file("non_volatile_file.properties")
        expand_workspace_status(
            actions,
            status_file = ctx.info_file,
            template = ctx.file._info_template,
            output = info_file,
            command = _TRANSFORM_INFO,
        )
        outputs.append(info_file)
        outputs.append(version_file)
    else:
        output_redacted_file = actions.declare_file("redacted_file.properties")
        actions.symlink(output = output_redacted_file, target_file = ctx.file._redacted_file)
        outputs.append(output_redacted_file)
    return outputs

def _impl(ctx):
    output_groups = {
        "non_redacted_build_info_files": depset(_get_build_info_files(ctx, stamp = True)),
        "redacted_build_info_files": depset(_get_build_info_files(ctx, stamp = False)),
    }
    return OutputGroupInfo(**output_groups)

bazel_java_build_info = rule(
    implementation = _impl,
    attrs = {
        "_version_template": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:volatile_file.properties.template",
            allow_single_file = True,
        ),
        "_info_template": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:non_volatile_file.properties.template",
            allow_single_file = True,
        ),
        "_redacted_file": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:redacted_file.properties.template",
            allow_single_file = True,
        ),
    },
)
