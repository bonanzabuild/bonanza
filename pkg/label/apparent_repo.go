package label

import (
	"errors"
	"regexp"
)

// ApparentRepo can store the name of an apparent repo, such as
// "bazel_tools" or "rules_go".
type ApparentRepo struct {
	value string
}

const validApparentRepoPattern = `([a-zA-Z][-.\w]*|_builtins)`

var validApparentRepoRegexp = regexp.MustCompile("^" + validApparentRepoPattern + "$")

var errInvalidApparentRepo = errors.New("apparent repo name must match " + validApparentRepoPattern)

// NewApparentRepo validates that the provided string is an apparent
// repo name. Upon success, an instance of ApparentRepo is returned that
// wraps the value.
func NewApparentRepo(value string) (ApparentRepo, error) {
	if !validApparentRepoRegexp.MatchString(value) {
		return ApparentRepo{}, errInvalidApparentRepo
	}
	return ApparentRepo{value: value}, nil
}

// EmptyApparentRepo is the apparent repo name of labels of the form
// "@//pkg:target". Unlike names returned by NewApparentRepo(), it can
// only be obtained by parsing such a label. Bazel only adds it to the
// repo mapping of the root module, where it refers to the root
// module's own repo.
var EmptyApparentRepo = ApparentRepo{}

func (r ApparentRepo) String() string {
	return r.value
}
