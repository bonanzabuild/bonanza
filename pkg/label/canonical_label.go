package label

import (
	"fmt"
	"strings"

	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
)

// CanonicalLabel is a label string that is prefixed with a canonical
// repo name. This type can be used to refer to a single target in an
// unambiguous way.
type CanonicalLabel struct {
	value string
}

// validatePackageAndTargetName returns an error if the parts of a label
// or target pattern preceding and following its first ':' are not a
// valid package name and target name. The package name is empty for
// targets in the root package, or in the current package for relative
// labels.
func validatePackageAndTargetName(packageName, targetName string, isTargetPattern bool) error {
	if isTargetPattern {
		if isRecursive, err := validateRecursivePackageName(packageName); isRecursive {
			if err != nil {
				return err
			}
			switch targetName {
			case "all", "all-targets", "*":
				return nil
			}
			return fmt.Errorf("\"...\" may only be followed by \":all\", \":all-targets\" or \":*\", not %q", ":"+targetName)
		}
	}
	if packageName != "" {
		if err := validateName(packageName, packageNameKind); err != nil {
			return err
		}
	}
	return validateName(targetName, targetNameKind)
}

// validateInRepoPart returns an error if the part of a label or target
// pattern following the "//" after the repo name is not valid.
func validateInRepoPart(s string, isTargetPattern bool) error {
	// Package names and target names cannot contain colons, meaning
	// that the first colon separates them.
	packageName, targetName, hasTargetName := strings.Cut(s, ":")
	if hasTargetName {
		return validatePackageAndTargetName(packageName, targetName, isTargetPattern)
	}
	if isTargetPattern {
		if isRecursive, err := validateRecursivePackageName(s); isRecursive {
			return err
		}
	}
	return validateName(s, packageNameKind)
}

// labelOrTargetPatternKind returns the kind of value ("label" or
// "target pattern") with which error messages refer to a label or
// target pattern.
func labelOrTargetPatternKind(isTargetPattern bool) string {
	if isTargetPattern {
		return "target pattern"
	}
	return "label"
}

// validateCanonicalLabelOrTargetPattern returns an error if a string is
// not a valid canonical label or canonical target pattern.
func validateCanonicalLabelOrTargetPattern(s string, isTargetPattern bool) error {
	remainder, err := cutCanonicalRepo(s, labelOrTargetPatternKind(isTargetPattern))
	if err != nil {
		return err
	}
	inRepoPart, ok, err := cutInRepoPart(s, remainder)
	if !ok {
		return err
	}
	return validateInRepoPart(inRepoPart, isTargetPattern)
}

// removeLabelTargetNameIfRedundant checks whether the target name
// contained in a label is identical to the last component of the repo
// name (@foo//:foo) or package path (@foo//bar:bar). If so, the target
// name is removed.
func removeLabelTargetNameIfRedundant(label string) string {
	if targetNameOffset := strings.IndexByte(label, ':'); targetNameOffset >= 0 {
		targetName := label[targetNameOffset+1:]
		canonicalPackage := label[:targetNameOffset]
		var lastComponent string
		if canonicalRepo, ok := strings.CutSuffix(canonicalPackage, "//"); ok {
			if strings.HasPrefix(canonicalRepo, "@@[") {
				// Resolved label of shape
				// "@@[error message]//:foo". These
				// labels should always keep their
				// target name. We shouldn't convert
				// "@@[x]//:[x]" to "@@[x]".
				return label
			}
			canonicalPackage = canonicalRepo
			lastComponent = strings.TrimLeft(canonicalPackage, "@")
		} else {
			lastComponent = canonicalPackage[strings.LastIndexByte(canonicalPackage, '/')+1:]
		}
		if targetName == lastComponent {
			label = canonicalPackage
		}
	}
	return label
}

// NewCanonicalLabel creates a new CanonicalLabel based on the provided
// label value.
func NewCanonicalLabel(value string) (CanonicalLabel, error) {
	if err := validateCanonicalLabelOrTargetPattern(value, false); err != nil {
		return CanonicalLabel{}, err
	}
	return newValidCanonicalLabel(value), nil
}

func newValidCanonicalLabel(value string) CanonicalLabel {
	return CanonicalLabel{value: removeLabelTargetNameIfRedundant(value)}
}

// GetCanonicalPackage strips the target name from a label, thereby
// returning the canonical package name.
func (l CanonicalLabel) GetCanonicalPackage() CanonicalPackage {
	if offset := strings.IndexByte(l.value, ':'); offset >= 0 {
		return CanonicalPackage{value: strings.TrimSuffix(l.value[:offset], "//")}
	}
	return CanonicalPackage{value: l.value}
}

// GetCanonicalRepo returns the name of the canonical repo that is
// embedded in the label.
func (l CanonicalLabel) GetCanonicalRepo() CanonicalRepo {
	repo := l.value[2:]
	if offset := strings.IndexByte(repo, '/'); offset >= 0 {
		repo = repo[:offset]
	}
	return CanonicalRepo{value: repo}
}

// GetTargetName returns the name of the target within a package.
func (l CanonicalLabel) GetTargetName() TargetName {
	if offset := strings.IndexByte(l.value, ':'); offset >= 0 {
		// Label has an explicit target name.
		return TargetName{value: l.value[offset+1:]}
	}
	if offset := strings.LastIndexByte(l.value, '/'); offset >= 0 {
		// Derive the target name from the last component.
		return TargetName{value: l.value[offset+1:]}
	}
	// Derive the target name from the repo name.
	return TargetName{value: strings.TrimLeft(l.value, "@")}
}

// GetExternalRelativePath converts a label to a path that is relative to
// the "external/" directory containing all repos. This can be used in
// contexts where labels refer to paths of input files.
//
// For example, "@@a+//b/c:d" is converted to "a+/b/c/d".
func (l CanonicalLabel) GetExternalRelativePath() path.ComponentPath {
	return appendPathComponents(l.GetCanonicalPackage().GetExternalRelativePath(), l.GetTargetName().value)
}

// GetRepoRelativePath converts a label to a path that is relative to the
// root of the repo. This can be used in contexts where labels refer to
// paths of input files.
//
// For example, "@@a+//b/c:d" is converted to "b/c/d".
func (l CanonicalLabel) GetRepoRelativePath() path.ComponentPath {
	return appendPathComponents(l.GetCanonicalPackage().GetPackagePath(), l.GetTargetName().value)
}

func (l CanonicalLabel) String() string {
	return l.value
}

// Compare two canonical labels, returning -1, 0 or 1 if the first label
// is respectively smaller than, equal to or greater than the second.
//
// Labels are ordered by canonical repo name, followed by the components
// of the package path, followed by the target name. This corresponds to
// the order in which targets are encountered when traversing the
// directory hierarchy of a repo depth first, where the targets in a
// package precede the targets in its subpackages.
func (l CanonicalLabel) Compare(other CanonicalLabel) int {
	if c := strings.Compare(l.GetCanonicalRepo().value, other.GetCanonicalRepo().value); c != 0 {
		return c
	}
	if c := comparePackageNames(l.GetCanonicalPackage().GetPackageName(), other.GetCanonicalPackage().GetPackageName()); c != 0 {
		return c
	}
	return strings.Compare(l.GetTargetName().value, other.GetTargetName().value)
}

// comparePackageNames compares two package names by their components.
func comparePackageNames(a, b string) int {
	for a != b {
		if a == "" {
			return -1
		}
		if b == "" {
			return 1
		}
		aFirst, aRest, _ := strings.Cut(a, "/")
		bFirst, bRest, _ := strings.Cut(b, "/")
		if c := strings.Compare(aFirst, bFirst); c != 0 {
			return c
		}
		a, b = aRest, bRest
	}
	return 0
}

// AppendStarlarkIdentifier appends a Starlark identifier to a label,
// resulting in the canonical name of a Starlark identifier.
func (l CanonicalLabel) AppendStarlarkIdentifier(identifier StarlarkIdentifier) CanonicalStarlarkIdentifier {
	return CanonicalStarlarkIdentifier{
		value: l.value + "%" + identifier.value,
	}
}

// AsAbsolute converts a canonical label to an absolute label. As
// canonical labels are a subset of absolute labels, this function
// leaves the value as is.
func (l CanonicalLabel) AsAbsolute() AbsoluteLabel {
	return AbsoluteLabel{value: l.value}
}

// AsResolved converts a canonical label to a resolved label. As
// canonical labels can always be resolved successfully, this function
// leaves the value as is.
func (l CanonicalLabel) AsResolved() ResolvedLabel {
	return ResolvedLabel{value: l.value}
}
