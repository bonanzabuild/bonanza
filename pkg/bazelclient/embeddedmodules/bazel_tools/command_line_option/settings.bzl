load("@bazel_skylib//rules:common_settings.bzl", "BuildSettingInfo")

def _simple_impl(ctx):
    return [BuildSettingInfo(value = ctx.build_setting_value)]

bool_flag = rule(
    implementation = _simple_impl,
    build_setting = config.bool(flag = True),
    needs = [],
)

int_flag = rule(
    implementation = _simple_impl,
    build_setting = config.int(flag = True),
    needs = [],
)

label_list_flag = rule(
    implementation = _simple_impl,
    build_setting = config.label_list(flag = True),
    needs = [],
)

string_dict_flag = rule(
    implementation = _simple_impl,
    build_setting = config.string_dict(flag = True),
    needs = [],
)

string_list_flag = rule(
    implementation = _simple_impl,
    build_setting = config.string_list(flag = True),
    needs = [],
)

repeatable_string_list_flag = rule(
    implementation = _simple_impl,
    build_setting = config.string_list(flag = True, repeatable = True),
    needs = [],
)

def _string_impl(ctx):
    if ctx.attr.values and ctx.build_setting_value not in ctx.attr.values:
        fail("value '%s' is not one of %s" % (ctx.build_setting_value, ctx.attr.values))
    return [BuildSettingInfo(value = ctx.build_setting_value)]

string_flag = rule(
    implementation = _string_impl,
    attrs = {
        "values": attr.string_list(),
    },
    build_setting = config.string(flag = True),
    needs = [],
)

# Aliases of build settings that are provided by other modules. The
# command line flag parser is generated from the BUILD file without
# loading other modules, meaning that the type of the build setting needs
# to be part of the name of the function that is called.

def bool_flag_alias(name, actual, visibility = None):
    native.alias(
        name = name,
        actual = actual,
        visibility = visibility,
    )

def string_flag_alias(name, actual, visibility = None):
    native.alias(
        name = name,
        actual = actual,
        visibility = visibility,
    )
