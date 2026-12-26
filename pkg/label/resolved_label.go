package label

import (
	"errors"
	"fmt"
	"strings"
)

var (
	errResolvedLabelUnterminatedErrorMessage = errors.New("error message of resolved label lacks a closing ']'")
	errResolvedLabelEmptyErrorMessage        = errors.New("error message of resolved label is empty")
)

// ResolvedLabel corresponds to a label for which resolution to a
// canonical label has been attempted. The label is either a canonical
// label, or it is a label for which resolution to a canonical label
// failed. In that case the repo name consists of an error message
// enclosed in square brackets (i.e., @@[error message]//package:target).
type ResolvedLabel struct {
	value string
}

// NewResolvedLabel creates a new label for which resolution to a
// canonical label has been attempted.
func NewResolvedLabel(value string) (ResolvedLabel, error) {
	// Canonical repo names start with a lowercase letter, meaning
	// that "@@[" can only start an error message.
	if messageAndRemainder, ok := strings.CutPrefix(value, "@@["); ok {
		// Error messages cannot contain closing brackets.
		message, remainder, ok := strings.Cut(messageAndRemainder, "]")
		if !ok {
			return ResolvedLabel{}, errResolvedLabelUnterminatedErrorMessage
		}
		if message == "" {
			return ResolvedLabel{}, errResolvedLabelEmptyErrorMessage
		}
		inRepoPart, ok, err := cutInRepoPart(value, remainder)
		if !ok {
			if err == nil {
				// Unlike canonical repo names, error
				// messages cannot form a label on their
				// own.
				err = fmt.Errorf("repo %q must be followed by \"//\"", value)
			}
			return ResolvedLabel{}, err
		}
		if err := validateInRepoPart(inRepoPart, false); err != nil {
			return ResolvedLabel{}, err
		}
	} else if err := validateCanonicalLabelOrTargetPattern(value, false); err != nil {
		return ResolvedLabel{}, err
	}
	return newValidResolvedLabel(value), nil
}

func newValidResolvedLabel(value string) ResolvedLabel {
	return ResolvedLabel{value: removeLabelTargetNameIfRedundant(value)}
}

func (l ResolvedLabel) String() string {
	return l.value
}

func (l ResolvedLabel) asCanonical() (CanonicalLabel, bool) {
	if l.value[2] != '[' {
		return CanonicalLabel{value: l.value}, true
	}
	return CanonicalLabel{}, false
}

// AsCanonical returns the canonical label corresponding to the current
// label value if the label does not contain an error message.
func (l ResolvedLabel) AsCanonical() (CanonicalLabel, error) {
	if canonicalLabel, ok := l.asCanonical(); ok {
		return canonicalLabel, nil
	}

	// Extract the error message out of the label.
	errorMessage := l.value[len("@@["):]
	return CanonicalLabel{}, errors.New(errorMessage[:strings.IndexByte(errorMessage, ']')])
}

// GetPackageName returns the package name of the resolved label. For
// labels in the root package the empty string is returned.
func (l ResolvedLabel) GetPackageName() string {
	if canonicalLabel, ok := l.asCanonical(); ok {
		return canonicalLabel.GetCanonicalPackage().GetPackageName()
	}

	// Label has an error message. Skip past the error message first
	// before attempting to obtain the package path.
	errorMessage := l.value[len("@@["):]
	packagePath := errorMessage[strings.IndexByte(errorMessage, ']')+len("]//"):]
	if colonOffset := strings.IndexByte(packagePath, ':'); colonOffset >= 0 {
		packagePath = packagePath[:colonOffset]
	}
	return packagePath
}

// GetTargetName returns the target name of the resolved label.
func (l ResolvedLabel) GetTargetName() TargetName {
	if canonicalLabel, ok := l.asCanonical(); ok {
		return canonicalLabel.GetTargetName()
	}

	// Label has an error message. Skip past the error message first
	// before attempting to obtain the package path.
	errorMessage := l.value[len("@@["):]
	packagePath := errorMessage[strings.IndexByte(errorMessage, ']')+len("]//"):]
	if colonOffset := strings.IndexByte(packagePath, ':'); colonOffset >= 0 {
		return TargetName{value: packagePath[colonOffset+1:]}
	}
	return TargetName{value: packagePath[strings.LastIndexByte(packagePath, '/')+1:]}
}

// AppendTargetName appends a target name to the package of the resolved
// label.
//
// TODO: Instead of having this method, should we add a ResolvedPackage
// for consistency with CanonicalPackage?
func (l ResolvedLabel) AppendTargetName(targetName TargetName) ResolvedLabel {
	if canonicalLabel, ok := l.asCanonical(); ok {
		// Label is canonical. Go through the
		return canonicalLabel.
			GetCanonicalPackage().
			AppendTargetName(targetName).
			AsResolved()
	}

	packagePathOffset := len("@@[")
	packagePathOffset += strings.IndexByte(l.value[packagePathOffset:], ']') + len("]//")
	if colonOffset := strings.IndexByte(l.value[packagePathOffset:], ':'); colonOffset >= 0 {
		// @@[message]//a/b:c -> @@[message]//a/b:d.
		return newValidResolvedLabel(l.value[:packagePathOffset+colonOffset+1] + targetName.String())
	}

	// @@[message]//a/b -> @@[message]//a/b:d.
	return newValidResolvedLabel(l.value + ":" + targetName.String())
}
