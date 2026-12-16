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

"""A rule for getting transliterated build info files for C++."""

load(":expand_workspace_status.bzl", "expand_workspace_status")

# Values are assigned to variables first, so that failures to obtain
# them cause the action to fail.
_TRANSFORM_VERSION = """
timestamp="$(get BUILD_TIMESTAMP)"
substitute "{BUILD_SCM_REVISION}" "$(get BUILD_SCM_REVISION 0)"
substitute "{BUILD_SCM_STATUS}" "$(get BUILD_SCM_STATUS "")"
substitute "{BUILD_TIMESTAMP}" "$timestamp"
"""

_TRANSFORM_INFO = """
substitute "{BUILD_EMBED_LABEL}" "$(get BUILD_EMBED_LABEL "")"
substitute "{BUILD_HOST}" "$(get BUILD_HOST hostname)"
substitute "{BUILD_USER}" "$(get BUILD_USER username)"
"""

def _get_build_info_files(ctx, stamp):
    actions = ctx.actions
    outputs = []
    if stamp:
        version_file = actions.declare_file("volatile_file.h")
        expand_workspace_status(
            actions,
            status_file = ctx.version_file,
            template = ctx.file._version_template,
            output = version_file,
            command = _TRANSFORM_VERSION,
        )
        info_file = actions.declare_file("non_volatile_file.h")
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
        output_redacted_file = actions.declare_file("redacted_file.h")
        actions.symlink(output = output_redacted_file, target_file = ctx.file._redacted_file)
        outputs.append(output_redacted_file)
    return outputs

def _impl(ctx):
    output_groups = {
        "non_redacted_build_info_files": depset(_get_build_info_files(ctx, stamp = True)),
        "redacted_build_info_files": depset(_get_build_info_files(ctx, stamp = False)),
    }
    return OutputGroupInfo(**output_groups)

bazel_cc_build_info = rule(
    implementation = _impl,
    attrs = {
        "_version_template": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:volatile_file.h.template",
            allow_single_file = True,
        ),
        "_info_template": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:non_volatile_file.h.template",
            allow_single_file = True,
        ),
        "_redacted_file": attr.label(
            default = "@bazel_tools//tools/build_defs/build_info/templates:redacted_file.h.template",
            allow_single_file = True,
        ),
    },
)
