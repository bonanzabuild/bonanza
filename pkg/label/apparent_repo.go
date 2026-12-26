package label

import (
	"errors"
	"fmt"
)

// ApparentRepo can store the name of an apparent repo, such as
// "bazel_tools" or "rules_go".
type ApparentRepo struct {
	value string
}

const validApparentRepoPattern = `([a-zA-Z][-.\w]*|_builtins)`

var errEmptyApparentRepo = errors.New("apparent repo name is empty")

// validateApparentRepo returns an error if a string is not a valid
// apparent repo name, consisting of ASCII letters, digits, '-', '.' and
// '_', and starting with a letter. The only exception is "_builtins".
func validateApparentRepo(s string) error {
	if s == "" {
		return errEmptyApparentRepo
	}
	if b := s[0]; !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z') {
		if s == "_builtins" {
			return nil
		}
		if b == '_' {
			return fmt.Errorf("apparent repo name %q must start with a letter, as only \"_builtins\" may start with '_'", s)
		}
		return fmt.Errorf("apparent repo name %q must start with a letter, not %s", s, formatCharacter(s))
	}
	for i := 1; i < len(s); i++ {
		if b := s[i]; !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '.' || b == '_') {
			return fmt.Errorf("apparent repo name %q may only contain letters, digits, '-', '.' and '_', not %s", s, formatCharacter(s[i:]))
		}
	}
	return nil
}

// NewApparentRepo validates that the provided string is an apparent
// repo name. Upon success, an instance of ApparentRepo is returned that
// wraps the value.
func NewApparentRepo(value string) (ApparentRepo, error) {
	if err := validateApparentRepo(value); err != nil {
		return ApparentRepo{}, err
	}
	return ApparentRepo{value: value}, nil
}

func (r ApparentRepo) String() string {
	return r.value
}
