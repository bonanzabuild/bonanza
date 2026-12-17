package starlark

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	pg_label "bonanza.build/pkg/label"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/syntax"
	"bonanza.build/pkg/starlark/unpack"

	"github.com/buildbarn/bb-storage/pkg/util"
)

// TransitionOutput is the value that a transition assigns to a build
// setting. The value has not been canonicalized to the type of the
// build setting yet.
type TransitionOutput struct {
	BuildSettingLabel pg_label.ResolvedLabel
	Value             eval.Value
}

// commandLineOptionPackage is the package that Bazel uses to refer to
// its native command line options. We map it to a package under
// @bazel_tools containing regular user defined build settings.
var commandLineOptionPackage = util.Must(pg_label.NewCanonicalPackage("@@bazel_tools+//command_line_option"))

// buildSettingLabelUnpackerInto is an unpacker for the labels of build
// settings that are set by a transition, in cases where the labels are
// resolved immediately.
//
// Only strings of the form "//command_line_option:foo" have a special
// meaning, referring to the native command line option in
// @bazel_tools. Other labels are unpacked using the provided label
// unpacker. This includes Label objects such as
// Label("//command_line_option:foo"), as these always refer to a
// target in a specific repo.
type buildSettingLabelUnpackerInto struct {
	labelUnpackerInto unpack.UnpackerInto[pg_label.ResolvedLabel]
}

func (ui buildSettingLabelUnpackerInto) UnpackInto(thread *eval.Thread, v eval.Value, dst *pg_label.ResolvedLabel) error {
	s, ok, err := eval.AsString(thread, v)
	if err != nil {
		return err
	}
	if !ok {
		return ui.labelUnpackerInto.UnpackInto(thread, v, dst)
	}
	if commandLineOption, ok := strings.CutPrefix(s, "//command_line_option:"); ok {
		targetName, err := pg_label.NewTargetName(commandLineOption)
		if err != nil {
			return fmt.Errorf("invalid build setting label %#v: %w", s, err)
		}
		*dst = commandLineOptionPackage.AppendTargetName(targetName).AsResolved()
		return nil
	}
	if err := ui.labelUnpackerInto.UnpackInto(thread, v, dst); err != nil {
		return fmt.Errorf("build setting label %#v: %w", s, err)
	}
	return nil
}

func (ui buildSettingLabelUnpackerInto) Canonicalize(thread *eval.Thread, v eval.Value) (eval.Value, error) {
	// Keep the label as written, as resolved labels that refer to
	// unknown repos cannot be parsed as labels again.
	var l pg_label.ResolvedLabel
	if err := ui.UnpackInto(thread, v, &l); err != nil {
		return nil, err
	}
	return v, nil
}

func (buildSettingLabelUnpackerInto) GetConcatenationOperator() syntax.Token {
	return 0
}

// TransitionOutputConfiguration is one of the configurations returned
// by a transition's implementation function. Outputs are keyed by the
// build setting labels, as unpacked by the label unpacker provided to
// NewTransitionOutputConfigurationsUnpackerInto().
type TransitionOutputConfiguration[TLabel comparable] struct {
	Key     string
	Outputs map[TLabel]eval.Value
}

type transitionOutputConfigurationsUnpackerInto[TLabel comparable] struct {
	labelUnpacker unpack.UnpackerInto[TLabel]
}

// NewTransitionOutputConfigurationsUnpackerInto creates an unpacker for
// the return value of a transition's implementation function. A 1:1
// transition returns a single dict of build setting values, while a
// 1:2+ transition returns a list or a dict of such dicts. The labels of
// the build settings are unpacked using the provided unpacker. The
// resulting list is sorted by key.
func NewTransitionOutputConfigurationsUnpackerInto[TLabel comparable](labelUnpacker unpack.UnpackerInto[TLabel]) unpack.UnpackerInto[[]TransitionOutputConfiguration[TLabel]] {
	return transitionOutputConfigurationsUnpackerInto[TLabel]{
		labelUnpacker: labelUnpacker,
	}
}

func (ui transitionOutputConfigurationsUnpackerInto[TLabel]) UnpackInto(thread *eval.Thread, v eval.Value, dst *[]TransitionOutputConfiguration[TLabel]) error {
	outputsUnpackerInto := unpack.Dict(ui.labelUnpacker, unpack.Any)
	var configurations map[string]map[TLabel]eval.Value
	switch typedV := v.(type) {
	case eval.List, eval.Tuple:
		// 1:2+ transition in the form of a list.
		var outputsList []map[TLabel]eval.Value
		if err := unpack.List(outputsUnpackerInto).UnpackInto(thread, typedV, &outputsList); err != nil {
			return err
		}
		configurations = make(map[string]map[TLabel]eval.Value, len(outputsList))
		for i, outputs := range outputsList {
			configurations[strconv.FormatInt(int64(i), 10)] = outputs
		}
	case eval.Dict:
		// If the implementation function returns a dict, this
		// can either be a 1:1 transition or a 1:2+ transition
		// in the form of a dictionary of dictionaries. Check
		// whether the return value is a dict of dicts.
		gotEntries := false
		dictOfDicts := true
		var errIter error
		for _, value := range typedV.Items(thread, &errIter) {
			gotEntries = true
			if _, ok := value.(eval.Dict); !ok {
				dictOfDicts = false
				break
			}
		}
		if errIter != nil {
			return errIter
		}
		if gotEntries && dictOfDicts {
			// 1:2+ transition in the form of a dictionary.
			if err := unpack.Dict(unpack.String, outputsUnpackerInto).UnpackInto(thread, typedV, &configurations); err != nil {
				return err
			}
		} else {
			// 1:1 transition. Like in Bazel, its configuration
			// has key "", which is also the key of an edge
			// without a transition.
			var outputs map[TLabel]eval.Value
			if err := outputsUnpackerInto.UnpackInto(thread, typedV, &outputs); err != nil {
				return err
			}
			configurations = map[string]map[TLabel]eval.Value{
				"": outputs,
			}
		}
	default:
		return fmt.Errorf("got %s, want list or dict", v.Type())
	}

	sortedConfigurations := make([]TransitionOutputConfiguration[TLabel], 0, len(configurations))
	for key, outputs := range configurations {
		sortedConfigurations = append(sortedConfigurations, TransitionOutputConfiguration[TLabel]{
			Key:     key,
			Outputs: outputs,
		})
	}
	slices.SortFunc(sortedConfigurations, func(a, b TransitionOutputConfiguration[TLabel]) int {
		return strings.Compare(a.Key, b.Key)
	})
	*dst = sortedConfigurations
	return nil
}

func (ui transitionOutputConfigurationsUnpackerInto[TLabel]) Canonicalize(thread *eval.Thread, v eval.Value) (eval.Value, error) {
	var configurations []TransitionOutputConfiguration[TLabel]
	if err := ui.UnpackInto(thread, v, &configurations); err != nil {
		return nil, err
	}
	return v, nil
}

func (transitionOutputConfigurationsUnpackerInto[TLabel]) GetConcatenationOperator() syntax.Token {
	return 0
}
