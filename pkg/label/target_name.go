package label

import (
	"errors"
	"fmt"
	"regexp"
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

var validTargetNameRegexp = regexp.MustCompile("^" + validTargetNamePattern + "$")

var errInvalidTargetName = errors.New("Target name must match " + validTargetNamePattern)

// NewTargetName validates that a string containing a target name is
// valid. If so, an instance of TargetName that wraps the value is
// returned.
func NewTargetName(value string) (TargetName, error) {
	if !validTargetNameRegexp.MatchString(value) {
		return TargetName{}, errInvalidTargetName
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
