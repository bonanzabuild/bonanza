package label

import (
	"errors"
	"fmt"
	"strings"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// CanonicalRepo corresponds to the canonical name of a repo, without
// the leading "@@". Canonical repo names can refer to a module instance
// (e.g., "rules_go+") or a repo declared by a module extension or repo
// rule (e.g., "gazelle++abcdef+go_deps+org_golang_x_lint" or
// "rules_foo+++my_repo").
type CanonicalRepo struct {
	value string
}

const validCanonicalRepoPattern = validModuleInstancePattern +
	`(\+(` + validModuleExtensionHashPattern + `\+` + validStarlarkIdentifierPattern + `)?\+` + validApparentRepoPattern + `)?`

var errEmptyCanonicalRepo = errors.New("canonical repo name is empty")

// validateCanonicalRepo returns an error if a string is not a valid
// canonical repo name.
func validateCanonicalRepo(s string) error {
	// None of the components of a canonical repo name can contain
	// a '+'. A name containing a single '+' is a module instance.
	// Otherwise the last '+' separates the module extension from
	// the apparent repo name.
	moduleExtensionEnd := strings.LastIndexByte(s, '+')
	if moduleExtensionEnd < 0 {
		if s == "" {
			return errEmptyCanonicalRepo
		}
		return fmt.Errorf("canonical repo name %q lacks a '+' after the module name", s)
	}
	moduleExtension, apparentRepo := s[:moduleExtensionEnd], s[moduleExtensionEnd+1:]
	moduleEnd := strings.IndexByte(moduleExtension, '+')
	if moduleEnd < 0 {
		return validateModuleInstance(s)
	}
	if apparentRepo == "" {
		return fmt.Errorf("canonical repo name %q lacks a repo name after the last '+'", s)
	}
	// Module extensions contain at least two '+', as the fictive
	// one for repo rules is a module instance followed by a '+'.
	if strings.IndexByte(moduleExtension[moduleEnd+1:], '+') < 0 {
		return fmt.Errorf("canonical repo name %q lacks a module extension or '+' between the module instance and the repo name", s)
	}
	if err := validateModuleExtension(moduleExtension); err != nil {
		return err
	}
	return validateApparentRepo(apparentRepo)
}

// NewCanonicalRepo validates that the provided string is a canonical
// repo name. If so, an instance of CanonicalRepo is returned that wraps
// its value.
func NewCanonicalRepo(value string) (CanonicalRepo, error) {
	if err := validateCanonicalRepo(value); err != nil {
		return CanonicalRepo{}, err
	}
	return CanonicalRepo{value: value}, nil
}

// cutRepo splits the part of a label, target pattern or package
// following the leading "@" or "@@" into a repo name and a remainder.
// Repo names cannot contain '/' or ':', meaning that the first
// occurrence of either starts the remainder.
func cutRepo(s string) (repo, remainder string) {
	end := strings.IndexByte(s, '/')
	if end < 0 {
		end = len(s)
	}
	if colon := strings.IndexByte(s[:end], ':'); colon >= 0 {
		end = colon
	}
	return s[:end], s[end:]
}

// cutCanonicalRepo validates the "@@" and canonical repo name at the
// start of a canonical label, target pattern or package, and returns
// the remainder. The kind of value ("label", "target pattern" or
// "package") is used in error messages.
func cutCanonicalRepo(s, kind string) (string, error) {
	repoAndRemainder, ok := strings.CutPrefix(s, "@@")
	if !ok {
		return "", fmt.Errorf("canonical %s %q must start with \"@@\"", kind, s)
	}
	repo, remainder := cutRepo(repoAndRemainder)
	return remainder, validateCanonicalRepo(repo)
}

func (r CanonicalRepo) String() string {
	return r.value
}

// ToComponent returns the name of the repo as a pathname component. This
// is the name of the directory under external/ in which the contents of
// the repo are placed.
//
// Canonical repo names cannot contain slashes, and always contain a
// "+". This means that they are always valid pathname components.
func (r CanonicalRepo) ToComponent() path.Component {
	return path.MustNewComponent(r.value)
}

// GetModuleInstance strips the name of a module extension and apparent
// repo, if any, from the canonical repo name.
func (r CanonicalRepo) GetModuleInstance() ModuleInstance {
	versionIndex := strings.IndexByte(r.value, '+') + 1
	if offset := strings.IndexByte(r.value[versionIndex:], '+'); offset >= 0 {
		return ModuleInstance{value: r.value[:versionIndex+offset]}
	}
	return ModuleInstance{value: r.value}
}

// GetRootPackage returns the canonical package corresponding to
// top-level package in this repo. This can be used to construct labels
// for files that are typically placed in the root directory of a repo
// (e.g., MODULE.bazel, REPO.bazel).
func (r CanonicalRepo) GetRootPackage() CanonicalPackage {
	return CanonicalPackage{value: "@@" + r.value}
}

// GetModuleExtension returns true if the canonical repo belongs to a
// repo that was declared by a module extension. If so, the name of the
// module extension and apparent repo are returned separately.
func (r CanonicalRepo) GetModuleExtension() (ModuleExtension, ApparentRepo, bool) {
	repoIndex := strings.LastIndexByte(r.value, '+')
	moduleExtension := r.value[:repoIndex]
	if strings.IndexByte(moduleExtension, '+') < 0 {
		return ModuleExtension{}, ApparentRepo{}, false
	}
	return ModuleExtension{value: moduleExtension},
		ApparentRepo{value: r.value[repoIndex+1:]},
		true
}

func (r CanonicalRepo) applyToLabelOrTargetPattern(value string) string {
	if offset := strings.IndexByte(value, '/'); offset > 0 {
		// Translate "@from//x/y:z" to "@@to//x/y:z".
		return "@@" + r.value + value[offset:]
	}
	// Translate "@from" to "@@to//:from".
	return "@@" + r.value + "//:" + strings.TrimLeft(value, "@")
}

// AppendLabel appends a provided absolute label to a canonical repo
// name. Labels that start with two slashes are interpreted as referring
// to targets within this repo. The resulting label is apparent, because
// the provided label value may be prefixed with an apparent repo. It is
// the caller's responsibility to resolve the apparent repo to a
// canonical one.
func (r CanonicalRepo) AppendLabel(l AbsoluteLabel) ApparentLabel {
	if l.value[0] == '@' {
		return ApparentLabel{value: l.value}
	}
	// Absolute labels are already stored in canonical form. The
	// only case in which the target name becomes redundant is when
	// it is in the root package and matches the name of the repo
	// (e.g., "//:foo" relative to "@@foo").
	if targetName, ok := strings.CutPrefix(l.value, "//:"); ok && targetName == r.value {
		return ApparentLabel{value: "@@" + r.value}
	}
	return ApparentLabel{value: "@@" + r.value + l.value}
}
