package label

import (
	"fmt"
	"strings"
)

// validateApparentLabelOrTargetPattern returns an error if a string is
// not a valid apparent label or apparent target pattern.
func validateApparentLabelOrTargetPattern(s string, isTargetPattern bool) error {
	repoAndRemainder, ok := strings.CutPrefix(s, "@")
	if !ok {
		return fmt.Errorf("apparent %s %q must start with \"@\"", labelOrTargetPatternKind(isTargetPattern), s)
	}
	var repo, remainder string
	var err error
	if canonicalRepoAndRemainder, ok := strings.CutPrefix(repoAndRemainder, "@"); ok {
		repo, remainder = cutRepo(canonicalRepoAndRemainder)
		if repo == "" {
			// "@@" without a repo name refers to the main
			// repo, and must be followed by a package.
			inRepoPart, ok := strings.CutPrefix(remainder, "//")
			if !ok {
				return fmt.Errorf("apparent %s %q lacks a canonical repo name or \"//\" after \"@@\"", labelOrTargetPatternKind(isTargetPattern), s)
			}
			return validateInRepoPart(inRepoPart, isTargetPattern)
		}
		err = validateCanonicalRepo(repo)
	} else {
		repo, remainder = cutRepo(repoAndRemainder)
		err = validateApparentRepo(repo)
	}
	if err != nil {
		return err
	}
	inRepoPart, ok, err := cutInRepoPart(s, remainder)
	if !ok {
		return err
	}
	return validateInRepoPart(inRepoPart, isTargetPattern)
}

// ApparentLabel is a label string that is prefixed with either a
// canonical or apparent repo name. This type can be used to refer to
// a single target within the context of a given repository.
type ApparentLabel struct {
	value string
}

var _ Canonicalizable[CanonicalLabel] = ApparentLabel{}

func newValidApparentLabel(value string) ApparentLabel {
	return ApparentLabel{value: removeLabelTargetNameIfRedundant(value)}
}

// NewApparentLabel validates that the provided string is a valid
// apparent label. If so, an instance of ApparentLabel is returned that
// wraps the value.
func NewApparentLabel(value string) (ApparentLabel, error) {
	if err := validateApparentLabelOrTargetPattern(value, false); err != nil {
		return ApparentLabel{}, err
	}
	return newValidApparentLabel(value), nil
}

func (l ApparentLabel) String() string {
	return l.value
}

func hasCanonicalRepo(value string) bool {
	return len(value) > 2 && value[1] == '@' && value[2] != '/'
}

// AsCanonical upgrades an existing ApparentLabel to a CanonicalLabel if
// it prefixed with a canonical repo name.
func (l ApparentLabel) AsCanonical() (CanonicalLabel, bool) {
	if hasCanonicalRepo(l.value) {
		return CanonicalLabel{value: l.value}, true
	}
	return CanonicalLabel{}, false
}

func getApparentRepo(value string) (ApparentRepo, bool) {
	repo := value[1:]
	if repo[0] == '@' {
		return ApparentRepo{}, false
	}
	if offset := strings.IndexByte(repo, '/'); offset > 0 {
		repo = repo[:offset]
	}
	return ApparentRepo{value: repo}, true
}

// GetApparentRepo returns the apparent repo name of the label, if the
// label is not prefixed with a canonical repo name.
func (l ApparentLabel) GetApparentRepo() (ApparentRepo, bool) {
	return getApparentRepo(l.value)
}

// WithCanonicalRepo replaces the repo name of the label with a
// provided canonical repo name.
func (l ApparentLabel) WithCanonicalRepo(canonicalRepo CanonicalRepo) CanonicalLabel {
	return newValidCanonicalLabel(canonicalRepo.applyToLabelOrTargetPattern(l.value))
}

// AsResolvedWithError converts an apparent label to a canonical label
// containing an error message. This method can be called after
// attempting to resolve an apparent repo to a canonical repo fails.
func (l ApparentLabel) AsResolvedWithError(message string) ResolvedLabel {
	if strings.IndexByte(message, ']') >= 0 {
		panic("error message cannot contain closing brackets")
	}

	if offset := strings.IndexByte(l.value, '/'); offset > 0 {
		// Translate "@repo//x/y:z" to "@@[message]//x/y:z".
		return ResolvedLabel{value: "@@[" + message + "]" + l.value[offset:]}
	}
	// Translate "@repo" to "@@[message]//:repo".
	return ResolvedLabel{value: "@@[" + message + "]//:" + strings.TrimLeft(l.value, "@")}
}
