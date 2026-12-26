package label

import (
	"fmt"
	"strings"
)

// ModuleInstance is a pair of a module name and an optional module
// version. It is the leading part of a canonical repo name.
type ModuleInstance struct {
	value string
}

const validModuleInstancePattern = validModulePattern + `\+` + `(` + canonicalModuleVersionPattern + `)?`

// validateModuleInstance returns an error if a string is not a valid
// module instance, being a module name followed by a '+' and an
// optional module version without build identifiers.
func validateModuleInstance(s string) error {
	module, version, ok := strings.Cut(s, "+")
	if !ok {
		return fmt.Errorf("module instance %q lacks a '+' after the module name", s)
	}
	if err := validateModule(module); err != nil {
		return err
	}
	if version == "" {
		return nil
	}
	return validateCanonicalModuleVersion(version, version)
}

// NewModuleInstance validates that the provided string value
// corresponds to a valid Bazel module instance (i.e., module name and
// optional module version). Upon success, a ModuleInstance is returned
// that wraps the provided value.
func NewModuleInstance(value string) (ModuleInstance, error) {
	if err := validateModuleInstance(value); err != nil {
		return ModuleInstance{}, err
	}
	return ModuleInstance{value: value}, nil
}

func (mi ModuleInstance) String() string {
	return mi.value
}

// GetModule returns the leading module name that is part of the module
// instance.
func (mi ModuleInstance) GetModule() Module {
	return Module{value: mi.value[:strings.IndexByte(mi.value, '+')]}
}

// GetModuleVersion returns the trailing module version number that is
// part of the module instance. As module version numbers are optional,
// this function also returns a boolean value to indicate presence of
// the version number.
func (mi ModuleInstance) GetModuleVersion() (ModuleVersion, bool) {
	version := mi.value[strings.IndexByte(mi.value, '+')+1:]
	if version == "" {
		return ModuleVersion{}, false
	}
	return ModuleVersion{value: version}, true
}

// GetBareCanonicalRepo converts a module instance to a canonical repo
// name. This can be used to refer to the repo corresponding to the
// module instance itself (not one of its repos declared using module
// extensions or repo rules).
func (mi ModuleInstance) GetBareCanonicalRepo() CanonicalRepo {
	return CanonicalRepo{value: mi.value}
}

// GetRepoRulesModuleExtension returns the name of the fictive module
// extension that holds all repos declared using use_repo_rule() in the
// MODULE.bazel file of this module instance.
func (mi ModuleInstance) GetRepoRulesModuleExtension() ModuleExtension {
	return ModuleExtension{value: mi.value + "+"}
}
