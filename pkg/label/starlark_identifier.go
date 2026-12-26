package label

import (
	"errors"
	"fmt"
)

// StarlarkIdentifier corresponds to an identifier of a Starlark
// function, variable or constant.
type StarlarkIdentifier struct {
	value string
}

const (
	validStarlarkIdentifierPattern = `[a-zA-Z_]\w*`
)

var errEmptyStarlarkIdentifier = errors.New("Starlark identifier is empty")

// validateStarlarkIdentifier returns an error if a string is not a valid
// Starlark identifier, consisting of ASCII letters, digits and '_', and
// not starting with a digit.
func validateStarlarkIdentifier(s string) error {
	if s == "" {
		return errEmptyStarlarkIdentifier
	}
	for i := 0; i < len(s); i++ {
		switch b := s[i]; {
		case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b == '_':
		case b >= '0' && b <= '9':
			if i == 0 {
				return fmt.Errorf("Starlark identifier %q must start with a letter or '_', not %s", s, formatCharacter(s))
			}
		default:
			return fmt.Errorf("Starlark identifier %q may only contain letters, digits and '_', not %s", s, formatCharacter(s[i:]))
		}
	}
	return nil
}

// NewStarlarkIdentifier validates that a string containing a Starlark
// identifier is valid. If so, an instance of StarlarkIdentifier that
// wraps the value is returned.
func NewStarlarkIdentifier(value string) (StarlarkIdentifier, error) {
	if err := validateStarlarkIdentifier(value); err != nil {
		return StarlarkIdentifier{}, err
	}
	return StarlarkIdentifier{value: value}, nil
}

func (i StarlarkIdentifier) String() string {
	return i.value
}

// IsPublic returns true if the Starlark identifier refers to a
// function, variable or constant that is public (i.e., not beginning
// with an underscore).
func (i StarlarkIdentifier) IsPublic() bool {
	return i.value[0] != '_'
}
