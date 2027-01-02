"""Rule for providing the value of the --plugin flag to rules_java"""

load("@rules_java//java/common:java_plugin_info.bzl", "JavaPluginInfo")

def _java_plugins_flag_alias_impl(ctx):
    # Unlike Bazel, there is no --plugin flag. Act as if it is not set.
    return [JavaPluginInfo(runtime_deps = [])]

java_plugins_flag_alias = rule(
    implementation = _java_plugins_flag_alias_impl,
)
