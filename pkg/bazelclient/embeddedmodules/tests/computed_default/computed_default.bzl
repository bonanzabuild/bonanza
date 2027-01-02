"""Rule for testing attributes whose default value is a function."""

def _compute_dep(use_dep):
    return Label(":enabled.txt") if use_dep else None

def _check_computed_default_impl(ctx):
    actual = ctx.file._dep.basename if ctx.file._dep else ""
    if actual != ctx.attr.expected:
        fail("computed default is %r, while %r was expected" % (actual, ctx.attr.expected))
    return []

check_computed_default = rule(
    implementation = _check_computed_default_impl,
    attrs = {
        "expected": attr.string(),
        "use_dep": attr.bool(),
        "_dep": attr.label(
            allow_single_file = True,
            default = _compute_dep,
        ),
    },
)
