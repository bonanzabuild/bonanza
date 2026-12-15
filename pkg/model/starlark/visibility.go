package starlark

import (
	"fmt"

	"bonanza.build/pkg/encoding/protorecord"
	pg_label "bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/syntax"
	"bonanza.build/pkg/starlark/unpack"
	"bonanza.build/pkg/storage/object"
)

// MacroVisibility is the value of the "visibility" argument that is
// provided to the implementation function of a symbolic macro. It is
// opaque, as its only purpose is to be forwarded to the targets and
// macro instances declared by the macro. As the implementation function
// only has access to the visibility of the macro instance that is being
// expanded, the actual visibility is tracked by TargetRegistrar.
type MacroVisibility struct{}

var _ eval.Value = MacroVisibility{}

// Repr writes the representation of a Starlark macro visibility
// object.
func (MacroVisibility) Repr(_ *eval.Thread, p *eval.Printer) error {
	p.WriteString("<visibility>")
	return nil
}

// Type returns the type name of Starlark macro visibility objects.
func (MacroVisibility) Type() string {
	return "visibility"
}

// Truth returns whether a Starlark macro visibility object is "truthy"
// or "falsy". These objects are always "truthy".
func (MacroVisibility) Truth(*eval.Thread) (bool, error) {
	return true, nil
}

// visibilityArgument contains the value of a "visibility" argument that
// is provided to a function that declares a target or macro instance.
// Separate implementations are used for the top level of a BUILD file
// and for symbolic macros. It is nil if no visibility is provided
// explicitly.
type visibilityArgument[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] interface {
	getPackageGroup(tr *TargetRegistrar[TReference, TMetadata]) (model_core.PatchedMessage[protorecord.Built[model_starlark_pb.PackageGroupView], TMetadata], error)
}

// topLevelVisibilityArgument contains the value of a "visibility"
// argument that is provided at the top level of a BUILD file, which is
// a non-empty list of labels.
type topLevelVisibilityArgument[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct {
	labels []pg_label.ResolvedLabel
}

func (v topLevelVisibilityArgument[TReference, TMetadata]) getPackageGroup(tr *TargetRegistrar[TReference, TMetadata]) (model_core.PatchedMessage[protorecord.Built[model_starlark_pb.PackageGroupView], TMetadata], error) {
	group, err := NewPackageGroupFromVisibility[TMetadata](tr.context, v.labels, tr.encoder, tr.chunkingParameters, tr.objectManager)
	if err != nil {
		return model_core.PatchedMessage[protorecord.Built[model_starlark_pb.PackageGroupView], TMetadata]{}, err
	}
	return model_core.BuildPatched(group), nil
}

// getTopLevelMacroInstanceVisibility computes the visibility of a macro
// instance that is declared at the top level of a BUILD file, if
// visibility is provided explicitly. Such macro instances are always
// visible to the package itself.
func getTopLevelMacroInstanceVisibility(visibility []pg_label.ResolvedLabel, currentPackage pg_label.CanonicalPackage) []pg_label.ResolvedLabel {
	newVisibility := make([]pg_label.ResolvedLabel, 0, len(visibility)+1)
	for _, l := range visibility {
		if canonicalLabel, err := l.AsCanonical(); err == nil && canonicalLabel.GetCanonicalPackage().GetPackagePath() == "visibility" {
			switch canonicalLabel.GetTargetName().String() {
			case "public":
				// Already visible everywhere.
				return []pg_label.ResolvedLabel{l}
			case "private":
				// Only visible to the package.
				continue
			}
		}
		newVisibility = append(newVisibility, l)
	}
	return append(newVisibility, currentPackage.AppendTargetName(visibilityPackageTargetName).AsResolved())
}

type topLevelVisibilityUnpackerInto[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct {
	labels unpack.UnpackerInto[[]pg_label.ResolvedLabel]

	// If set, the visibility is that of a macro instance declared
	// in this package. In addition to the packages that are
	// provided explicitly, macro instances are always visible to
	// the location from which the macro is called.
	macroInstancePackage *pg_label.CanonicalPackage
}

func (ui topLevelVisibilityUnpackerInto[TReference, TMetadata]) UnpackInto(thread *eval.Thread, v eval.Value, dst *visibilityArgument[TReference, TMetadata]) error {
	var labels []pg_label.ResolvedLabel
	if err := ui.labels.UnpackInto(thread, v, &labels); err != nil {
		return err
	}
	if len(labels) == 0 {
		*dst = nil
		return nil
	}
	if ui.macroInstancePackage != nil {
		labels = getTopLevelMacroInstanceVisibility(labels, *ui.macroInstancePackage)
	}
	// The package group is only created once all targets have been
	// declared. Report invalid visibilities immediately, so that
	// errors refer to the right location.
	if err := checkVisibility(labels); err != nil {
		return err
	}
	*dst = topLevelVisibilityArgument[TReference, TMetadata]{labels: labels}
	return nil
}

func (ui topLevelVisibilityUnpackerInto[TReference, TMetadata]) Canonicalize(thread *eval.Thread, v eval.Value) (eval.Value, error) {
	return ui.labels.Canonicalize(thread, v)
}

func (topLevelVisibilityUnpackerInto[TReference, TMetadata]) GetConcatenationOperator() syntax.Token {
	return 0
}

// macroVisibilityArgument is the value of a "visibility" argument that
// is provided within a symbolic macro. It corresponds to the visibility
// that was provided to the macro's implementation function.
type macroVisibilityArgument[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct{}

func (macroVisibilityArgument[TReference, TMetadata]) getPackageGroup(tr *TargetRegistrar[TReference, TMetadata]) (model_core.PatchedMessage[protorecord.Built[model_starlark_pb.PackageGroupView], TMetadata], error) {
	// Targets and macro instances declared by symbolic macros are
	// always visible to the package containing the macro's
	// definition.
	return tr.addPackageToVisibility(tr.macro.visibility, tr.macro.definitionPackage)
}

type macroVisibilityUnpackerInto[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata] struct{}

func (macroVisibilityUnpackerInto[TReference, TMetadata]) UnpackInto(thread *eval.Thread, v eval.Value, dst *visibilityArgument[TReference, TMetadata]) error {
	switch v.(type) {
	case eval.NoneType:
		*dst = nil
	case MacroVisibility:
		*dst = macroVisibilityArgument[TReference, TMetadata]{}
	default:
		return fmt.Errorf("got %s, while within symbolic macros visibility can only be None or the visibility provided to the macro's implementation function", v.Type())
	}
	return nil
}

func (ui macroVisibilityUnpackerInto[TReference, TMetadata]) Canonicalize(thread *eval.Thread, v eval.Value) (eval.Value, error) {
	var visibility visibilityArgument[TReference, TMetadata]
	if err := ui.UnpackInto(thread, v, &visibility); err != nil {
		return nil, err
	}
	return v, nil
}

func (macroVisibilityUnpackerInto[TReference, TMetadata]) GetConcatenationOperator() syntax.Token {
	return 0
}
