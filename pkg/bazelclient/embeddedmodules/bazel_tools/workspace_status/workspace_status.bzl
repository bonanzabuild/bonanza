WorkspaceStatusInfo = provider(
    doc = "Files containing the workspace status, used for stamping.",
    fields = {
        "info_file": "File containing the values that rarely change.",
        "version_file": "File containing the values that may change at any time.",
    },
)

def _workspace_status_impl(ctx):
    # Only provide the files, as opposed to the values stored in them.
    # This prevents targets from being reanalyzed every time the
    # workspace status changes.
    return [WorkspaceStatusInfo(
        info_file = ctx.file.info_file,
        version_file = ctx.file.version_file,
    )]

workspace_status = rule(
    _workspace_status_impl,
    attrs = {
        "info_file": attr.label(
            allow_single_file = True,
            mandatory = True,
        ),
        "version_file": attr.label(
            allow_single_file = True,
            mandatory = True,
        ),
    },
    # The workspace status does not depend on the configuration. Don't
    # let every configuration have its own copy of this target.
    cfg = config.none(),
    needs = [],
    provides = [WorkspaceStatusInfo],
)
