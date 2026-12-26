package label

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// TargetName corresponds to the name of an addressable and/or buildable
// target within a package (e.g., "go_default_library").
type TargetName struct {
	value string
}

// formatCharacter formats the character at the start of a string for
// use in an error message. Bytes that are not part of a valid UTF-8
// sequence are printed in hexadecimal.
func formatCharacter(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError && size <= 1 {
		return fmt.Sprintf("byte 0x%02x", s[0])
	}
	return strconv.QuoteRune(r)
}

// nameKind is the kind of name validated by validateName().
type nameKind int

const (
	packageNameKind nameKind = iota
	// recursivePackageNameKind is the package name of a target
	// pattern that matches packages recursively, ending with
	// "/...". Only the components preceding the "..." are
	// validated, while errors quote the package name as written.
	recursivePackageNameKind
	targetNameKind
)

// validateName returns an error if a string is not a valid package or
// target name, consisting of one or more components separated by '/'.
// Components may contain all bytes except ASCII control characters
// (0x00-0x1f and 0x7f), '/', ':' and '\', and must contain a byte other
// than '.'. Components of target names may also consist of three or
// more dots. This ensures that both can be converted to pathname
// components, and that //a/b can be translated to //a/b:b.
//
// The name of the root package, being the empty string, is not
// accepted.
func validateName(s string, kind nameKind) error {
	kindName := "package name"
	if kind == targetNameKind {
		kindName = "target name"
	}
	if s == "" {
		return fmt.Errorf("%s is empty", kindName)
	}
	remainder := s
	if kind == recursivePackageNameKind {
		remainder = strings.TrimSuffix(s, "/...")
	}
	for {
		component, next, found := strings.Cut(remainder, "/")
		if component == "" {
			return fmt.Errorf("%s %q contains an empty component", kindName, s)
		}
		hasNonDot := false
		for i := 0; i < len(component); i++ {
			if b := component[i]; b < 0x20 || b == 0x7f || b == ':' || b == '\\' {
				return fmt.Errorf("%s %q must not contain %s", kindName, s, formatCharacter(component[i:]))
			} else if b != '.' {
				hasNonDot = true
			}
		}
		if !hasNonDot {
			switch {
			case kind != targetNameKind:
				return fmt.Errorf("%s %q must not contain component %q, as it consists solely of dots", kindName, s, component)
			case len(component) < 3:
				return fmt.Errorf("%s %q must not contain component %q, as it is not a valid pathname component", kindName, s, component)
			}
		}
		if !found {
			return nil
		}
		remainder = next
	}
}

// NewTargetName validates that a string containing a target name is
// valid. If so, an instance of TargetName that wraps the value is
// returned.
func NewTargetName(value string) (TargetName, error) {
	if err := validateName(value, targetNameKind); err != nil {
		return TargetName{}, err
	}
	return TargetName{value: value}, nil
}

func (tn TargetName) String() string {
	return tn.value
}

// GetSibling appends a provided target name to the directory portion of
// the current target name.
func (tn TargetName) GetSibling(child TargetName) TargetName {
	slash := strings.LastIndexByte(tn.value, '/')
	if slash < 0 {
		return child
	}
	return TargetName{value: tn.value[:slash+1] + child.value}
}

// ToComponentPath converts the target name to a path that is relative to
// the directory of the package containing the target.
func (tn TargetName) ToComponentPath() path.ComponentPath {
	return appendPathComponents(nil, tn.value)
}

// appendPathComponents splits a package or target name into pathname
// components, and appends these to a path. The name must already have
// been validated, as this guarantees that all of its components are
// valid. The name of the root package, being the empty string, does not
// contain any components.
func appendPathComponents(p path.ComponentPath, name string) path.ComponentPath {
	if name == "" {
		return p
	}
	p = slices.Grow(p, strings.Count(name, "/")+1)
	for component := range strings.SplitSeq(name, "/") {
		p = append(p, path.MustNewComponent(component))
	}
	return p
}
