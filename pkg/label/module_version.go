package label

import (
	"errors"
	"fmt"
	"strings"
)

// ModuleVersion are version number strings that correspond to the
// format that Bazel uses to version modules. The format is similar, but
// not identical to Semantic Versions.
//
// More details: https://bazel.build/external/module#version_format
type ModuleVersion struct {
	value string
}

const (
	versionIdentifierPattern      = `(0|[1-9][0-9]*|[0-9]*[a-zA-Z][0-9a-zA-Z]*)`
	prereleaseIdentifierPattern   = `(0|[1-9][0-9]*|[0-9]*[a-zA-Z-][0-9a-zA-Z-]*)`
	canonicalModuleVersionPattern = versionIdentifierPattern + `(\.` + versionIdentifierPattern + `)*` +
		`(-` + prereleaseIdentifierPattern + `(\.` + prereleaseIdentifierPattern + `)*)?`
)

// moduleVersionPart is one of the parts of a module version, each
// consisting of dot separated identifiers.
type moduleVersionPart int

const (
	// Release identifiers (e.g., "1.7.1") consist of letters and
	// digits.
	moduleVersionRelease moduleVersionPart = iota
	// Prerelease identifiers follow a '-' (e.g., "1.7.1-rc.1").
	// They may also contain '-'.
	moduleVersionPrerelease
	// Build identifiers follow a '+' (e.g., "1.7.1+build.5"). They
	// may also contain '-' and leading zeros, as they do not
	// affect precedence.
	moduleVersionBuild
)

var errEmptyModuleVersion = errors.New("module version is empty")

// validateModuleVersionPart returns an error if a part of a module
// version does not consist of valid identifiers.
func validateModuleVersionPart(version, identifiers string, part moduleVersionPart) error {
	for {
		identifier, remainder, found := strings.Cut(identifiers, ".")
		if identifier == "" {
			return fmt.Errorf("module version %q contains an empty identifier", version)
		}
		digitsOnly := true
		for i := 0; i < len(identifier); i++ {
			switch b := identifier[i]; {
			case b >= '0' && b <= '9':
			case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b == '-' && part != moduleVersionRelease:
				digitsOnly = false
			default:
				if part == moduleVersionRelease {
					return fmt.Errorf("module version identifier %q may only contain letters and digits, not %s", identifier, formatCharacter(identifier[i:]))
				}
				return fmt.Errorf("module version identifier %q may only contain letters, digits and '-', not %s", identifier, formatCharacter(identifier[i:]))
			}
		}
		// Leading zeros would cause different strings to have
		// the same precedence.
		if digitsOnly && part != moduleVersionBuild && len(identifier) > 1 && identifier[0] == '0' {
			return fmt.Errorf("module version identifier %q has a leading zero", identifier)
		}
		if !found {
			return nil
		}
		identifiers = remainder
	}
}

// validateCanonicalModuleVersion returns an error if the release and
// prerelease identifiers of a module version are not valid. Module
// versions without build identifiers are canonical, and are the form in
// which they are part of module instances. The full module version is
// used in error messages.
func validateCanonicalModuleVersion(version, canonical string) error {
	// Release identifiers cannot contain hyphens, meaning that the
	// first hyphen starts the prerelease identifiers.
	release, prerelease, hasPrerelease := strings.Cut(canonical, "-")
	if err := validateModuleVersionPart(version, release, moduleVersionRelease); err != nil {
		return err
	}
	if hasPrerelease {
		return validateModuleVersionPart(version, prerelease, moduleVersionPrerelease)
	}
	return nil
}

// NewModuleVersion validates that a string contains a valid a Bazel
// module version (e.g., "1.7.1" or "0.0.0-20241220-5e258e33". If so, it
// wraps the value in a ModuleVersion.
func NewModuleVersion(value string) (ModuleVersion, error) {
	if value == "" {
		return ModuleVersion{}, errEmptyModuleVersion
	}
	// None of the other identifiers can contain a '+', meaning that
	// the first one starts the build identifiers.
	canonical, build, hasBuild := strings.Cut(value, "+")
	if err := validateCanonicalModuleVersion(value, canonical); err != nil {
		return ModuleVersion{}, err
	}
	if hasBuild {
		if err := validateModuleVersionPart(value, build, moduleVersionBuild); err != nil {
			return ModuleVersion{}, err
		}
	}
	return ModuleVersion{value: value}, nil
}

func (mv ModuleVersion) String() string {
	return mv.value
}

func stripIdentifier(in *string, separators string) string {
	i := strings.IndexAny(*in, separators)
	if i < 0 {
		i = len(*in)
	}
	out := (*in)[:i]
	*in = (*in)[i:]
	return out
}

func identifierIsNumeric(in string) int {
	for i := 0; i < len(in); i++ {
		if in[i] < '0' || in[i] > '9' {
			return 0
		}
	}
	return 1
}

func stripSeparator(in *string) int {
	if len(*in) == 0 {
		return 0
	}
	c := (*in)[0]
	*in = (*in)[1:]
	switch c {
	case '-':
		return -1
	case '+':
		return 0
	case '.':
		return 1
	default:
		panic("strip*Identifier() stripped up to an unknown character type")
	}
}

// Compare two Bazel module version numbers along a total order.
func (mv ModuleVersion) Compare(other ModuleVersion) int {
	separators := "+.-"
	a, b := mv.value, other.value
	for {
		aIdentifier, bIdentifier := stripIdentifier(&a, separators), stripIdentifier(&b, separators)

		aIsNumeric, bIsNumeric := identifierIsNumeric(aIdentifier), identifierIsNumeric(bIdentifier)
		if d := bIsNumeric - aIsNumeric; d != 0 {
			// Numeric identifiers always have lower
			// precedence than non-numeric identifiers.
			return d
		}
		if aIsNumeric != 0 {
			// Identifiers consisting of only digits are
			// compared numerically. Because they cannot
			// have leading zeros, it is sufficient to
			// compare the lengths.
			if d := len(aIdentifier) - len(bIdentifier); d != 0 {
				return d
			}
		}
		if cmp := strings.Compare(aIdentifier, bIdentifier); cmp != 0 {
			return cmp
		}

		aSeparator, bSeparator := stripSeparator(&a), stripSeparator(&b)
		if d := aSeparator - bSeparator; d != 0 || aSeparator == 0 {
			return d
		}
		if aSeparator <= 0 {
			// Prerelease and build identifiers may contain
			// dashes. Stop treating the dash as the end of
			// an identifier.
			separators = "+."
		}
	}
}
