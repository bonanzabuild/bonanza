package label

import (
	"errors"
	"fmt"
)

// Module is the name of a Bazel module, as declared by calling module()
// in MODULE.bazel.
type Module struct {
	value string
}

const validModulePattern = "[a-z]([a-z0-9._-]*[a-z0-9])?"

var errEmptyModule = errors.New("module name is empty")

// validateModule returns an error if a string is not a valid Bazel
// module name. Module names consist of lowercase letters, digits, '.',
// '_' and '-'. They start with a letter and end with a letter or digit.
func validateModule(s string) error {
	if s == "" {
		return errEmptyModule
	}
	if b := s[0]; b < 'a' || b > 'z' {
		return fmt.Errorf("module name %q must start with a lowercase letter, not %s", s, formatCharacter(s))
	}
	for i := 1; i < len(s); i++ {
		switch b := s[i]; {
		case b >= 'a' && b <= 'z', b >= '0' && b <= '9':
		case b == '.' || b == '_' || b == '-':
			if i == len(s)-1 {
				return fmt.Errorf("module name %q must end with a lowercase letter or digit, not %s", s, formatCharacter(s[i:]))
			}
		default:
			return fmt.Errorf("module name %q may only contain lowercase letters, digits, '.', '_' and '-', not %s", s, formatCharacter(s[i:]))
		}
	}
	return nil
}

// NewModule validates that the provided string is a valid Bazel module
// name. If an instance of Module is returned that wraps the provided
// value.
func NewModule(value string) (Module, error) {
	if err := validateModule(value); err != nil {
		return Module{}, err
	}
	return Module{value: value}, nil
}

func (m Module) String() string {
	return m.value
}

// ToApparentRepo returns the apparent repo name that should be used if
// the bazel_dep() for this module does not have an explicit repo name
// set. As all module names are also valid apparent repo names, the
// module name is used as is.
func (m Module) ToApparentRepo() ApparentRepo {
	return ApparentRepo{value: m.value}
}

// ToModuleInstance appends a module version to a module name, thereby
// returning a module instance. This can be used to construct unique
// repo names if multiple_version_override() is used.
//
// As multiple_version_override() is only rarely used, this function is
// called without a version number most of the times, causing the
// version number in the module instance to remain empty.
func (m Module) ToModuleInstance(mv *ModuleVersion) ModuleInstance {
	if mv == nil {
		return ModuleInstance{value: m.value + "+"}
	}
	return ModuleInstance{value: m.value + "+" + mv.value}
}
