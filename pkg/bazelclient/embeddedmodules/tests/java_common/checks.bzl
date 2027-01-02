"""Rules for testing functions that are only accessible to rules_java."""

load("@rules_java//java/common/rules:java_package_configuration.bzl", "JavaPackageConfigurationInfo")
load(
    "@rules_java//java/private:java_common_internal.bzl",
    "collect_native_deps_dirs",
    "get_runtime_classpath_for_archive",
)

def _fake_tool_impl(ctx):
    executable = ctx.actions.declare_file(ctx.label.name + " executable")
    ctx.actions.write(executable, "", is_executable = True)
    other = ctx.actions.declare_file(ctx.label.name + ".other")
    ctx.actions.write(other, "")
    return [DefaultInfo(
        executable = executable,
        files = depset([executable, other]),
    )]

# An executable target that also has other default outputs.
fake_tool = rule(
    implementation = _fake_tool_impl,
    executable = True,
)

def _check_equal(what, actual, expected):
    if actual != expected:
        fail("%s yielded %s, while %s was expected" % (what, actual, expected))

def _check_javacopts_impl(ctx):
    info = ctx.attr.configuration[JavaPackageConfigurationInfo]
    rootpath = ctx.file.data.short_path
    _check_equal(
        "expand_java_opts()",
        [
            token
            for opts in info.javac_opts.to_list()
            for token in ctx.tokenize(opts)
        ],
        [
            opt.format(
                compilation_mode = ctx.var["COMPILATION_MODE"],
                execpath = ctx.file.data.path,
                package = rootpath.removesuffix(ctx.file.data.basename),
                rlocationpath = rootpath.removeprefix("../") if rootpath.startswith("../") else ctx.workspace_name + "/" + rootpath,
            )
            for opt in ctx.attr.expected
        ],
    )
    return []

check_javacopts = rule(
    implementation = _check_javacopts_impl,
    attrs = {
        "configuration": attr.label(
            providers = [JavaPackageConfigurationInfo],
        ),
        "data": attr.label(allow_single_file = True),
        "expected": attr.string_list(),
    },
)

def _check_collect_native_deps_dirs_impl(ctx):
    libraries = []
    package = ""
    for path, field in ctx.attr.libraries.items():
        file = ctx.actions.declare_file(path)
        ctx.actions.write(file, "")
        package = file.short_path.removesuffix(path)
        fields = {
            "dynamic_library": None,
            "interface_library": None,
            "static_library": None,
        }
        fields[field] = file
        libraries.append(struct(**fields))
    _check_equal(
        "collect_native_deps_dirs()",
        collect_native_deps_dirs(depset(libraries)),
        [package + expected for expected in ctx.attr.expected],
    )
    return []

check_collect_native_deps_dirs = rule(
    implementation = _check_collect_native_deps_dirs_impl,
    attrs = {
        "expected": attr.string_list(),
        "libraries": attr.string_dict(
            doc = "Maps paths of libraries to the field of LibraryToLink to set.",
        ),
    },
)

def _check_get_runtime_classpath_for_archive_impl(ctx):
    jars = []
    for name in ["a.jar", "b.jar", "c.jar"]:
        jar = ctx.actions.declare_file(ctx.label.name + "/" + name)
        ctx.actions.write(jar, "")
        jars.append(jar)
    a, b, c = jars
    for excluded, expected in [
        ([], [a, b, c]),
        ([b], [a, c]),
        ([a, b, c], []),
    ]:
        _check_equal(
            "get_runtime_classpath_for_archive()",
            get_runtime_classpath_for_archive(depset(jars), depset(excluded)).to_list(),
            expected,
        )
    return []

check_get_runtime_classpath_for_archive = rule(
    implementation = _check_get_runtime_classpath_for_archive_impl,
)
