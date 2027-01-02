"""Functions for expanding locations and make variables in attributes"""

def _file_execpath(f):
    return f.path

def _file_rootpath(f):
    return f.short_path

def _file_rlocationpath(f):
    # Files in external repositories have a short path of the form
    # "../repo/path", while files in the main repository have a short
    # path relative to the root of the main repository.
    short_path = f.short_path
    if short_path.startswith("../"):
        return short_path[3:]
    return "_main/" + short_path

def _shell_escape(path):
    # Use the same rules as Bazel, so that paths are only quoted if
    # Bazel does so as well.
    unsafe = path.strip("@%-_+:,./~0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ")
    if path and not unsafe and not path.startswith("~"):
        return path
    return "'%s'" % path.replace("'", "'\\''")

# Location functions supported by $(...) directives, mapping to a
# function that computes the path of a file, and whether the directive
# may expand to multiple files. ctx.expand_location() and
# ctx.resolve_command() expand $(location) to exec paths.
LOCATION_FUNCTIONS = {
    "execpath": (_file_execpath, False),
    "execpaths": (_file_execpath, True),
    "location": (_file_execpath, False),
    "locations": (_file_execpath, True),
    "rlocationpath": (_file_rlocationpath, False),
    "rlocationpaths": (_file_rlocationpath, True),
    "rootpath": (_file_rootpath, False),
    "rootpaths": (_file_rootpath, True),
}

def get_output_locations(outputs):
    """Returns the locations of the predeclared outputs of a rule.

    The return value can be provided to expand_location_directive().
    """
    all_targets = {}
    for output_name in dir(outputs):
        output = getattr(outputs, output_name)
        if type(output) == type([]):
            for o in output:
                all_targets[o.label] = ([o], None)
        elif output != None:
            # Optional attr.output() attributes that are not set
            # are None.
            all_targets[output.label] = ([output], None)
    return all_targets

def expand_location_directive(current_label, all_targets, location_functions, directive):
    """Expands the contents of a single $(...) directive.

    Args:
        current_label: Label of the target whose attribute is expanded.
        all_targets: Map of labels to the files they expand to, and the
            executable to use if the label expands to multiple files in a
            context where only a single file is permitted.
        location_functions: Location functions that are supported, such
            as LOCATION_FUNCTIONS.
        directive: The contents of the directive.

    Returns:
        The replacement string, or None if the directive does not call
        into a location function.
    """
    function_name, separator, label_str = directive.partition(" ")
    if not separator or function_name not in location_functions:
        return None
    get_path, multiple = location_functions[function_name]

    label = current_label.relative(label_str.strip())
    if label not in all_targets:
        fail("label %s in $(%s) is not declared as a prerequisite of this rule" % (label, directive))
    files, executable = all_targets[label]

    if multiple:
        if not files and executable:
            files = [executable]
        if not files:
            fail("label %s in $(%s) expression expands to no files" % (label, directive))
        return " ".join([_shell_escape(path) for path in sorted([get_path(f) for f in files])])

    if executable and len(files) != 1:
        files = [executable]
    if len(files) != 1:
        fail("label %s in $(%s) expression expands to %d files, please use $(%ss %s) instead" % (label, directive, len(files), function_name, label_str))
    return _shell_escape(get_path(files[0]))

def expand_make_variables(command, get_value):
    result = ""
    state = 0
    variable_name = ""
    for c in command.elems():
        if state == 0:
            if c == "$":
                state = 1
            else:
                result += c
        elif state == 1:
            if c == "(":
                state = 2
            elif c == "$":
                result += c
                state = 0
            else:
                result += get_value(c)
                state = 0
        elif state == 2:
            if c == ")":
                result += get_value(variable_name)
                variable_name = ""
                state = 0
            else:
                variable_name += c
        else:
            fail("bad state")

    if state != 0:
        fail("command terminates in the middle of a $ sequence")
    return result

def get_label_list_attr(attr, name):
    # Attributes having the right name, but a type other than
    # attr.label_list() must be ignored. Targets that are not
    # configured don't have any files.
    #
    # Unlike Bazel, attr.label() attributes having a user defined
    # transition are not ignored, as their values are lists as well.
    value = getattr(attr, name, None)
    if type(value) != "list":
        return []
    return [v for v in value if hasattr(v, "files")]
