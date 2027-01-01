package embeddedmodules_test

import (
	"encoding/binary"
	"fmt"
	"path"
	"strings"
	"testing"

	"bonanza.build/pkg/bazelclient/embeddedmodules"
	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark "bonanza.build/pkg/model/starlark"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/compile"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/resolve"
	"bonanza.build/pkg/starlark/syntax"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

// versionlessLabelResolver resolves all apparent repos to modules having
// the same name.
type versionlessLabelResolver struct{}

func (versionlessLabelResolver) GetCanonicalRepo(fromCanonicalRepo label.CanonicalRepo, toApparentRepo label.ApparentRepo) (*label.CanonicalRepo, error) {
	canonicalRepo, err := label.NewCanonicalRepo(toApparentRepo.String() + "+")
	if err != nil {
		return nil, err
	}
	return &canonicalRepo, nil
}

func (versionlessLabelResolver) GetRootModule() (label.Module, error) {
	return label.NewModule("root")
}

// newFile creates a source file having a given label.
func newFile(label string) eval.Value {
	return model_starlark.NewFile[object.LocalReference, model_core.ReferenceMetadata](
		model_core.NewSimpleMessage[object.LocalReference](
			protorecord.ToView((&model_starlark_pb.FileBuilder{}).SetLabel(label).Build()),
		),
	)
}

// builtinsLoader executes .bzl files that are part of the embedded
// modules, and any files that are loaded by them.
type builtinsLoader struct {
	builtins map[string]eval.Value
	globals  map[label.CanonicalLabel]map[string]eval.Value
}

func (l *builtinsLoader) load(thread *eval.Thread, filename label.CanonicalLabel, additionalSource string) (map[string]eval.Value, error) {
	if globals, ok := l.globals[filename]; ok {
		return globals, nil
	}

	canonicalPackage := filename.GetCanonicalPackage()
	source, err := embeddedmodules.Modules.ReadFile(path.Join(
		strings.TrimSuffix(canonicalPackage.GetCanonicalRepo().String(), "+"),
		canonicalPackage.GetPackagePath().GetUNIXString(),
		filename.GetTargetName().String(),
	))
	if err != nil {
		return nil, err
	}
	f, err := syntax.Parse(filename.String(), append(source, additionalSource...), syntax.Options{})
	if err != nil {
		return nil, err
	}
	universe := eval.Universe()
	m, err := resolve.File(
		f,
		&resolve.BzlDialect,
		func(name string) bool { _, ok := l.builtins[name]; return ok },
		func(name string) bool { _, ok := universe[name]; return ok },
	)
	if err != nil {
		return nil, err
	}
	module := model_starlark.NewBzlModule(filename, l.builtins, func(thread *eval.Thread, imp compile.Import) (eval.Value, error) {
		apparentLabel, err := canonicalPackage.AppendLabel(imp.Module)
		if err != nil {
			return nil, err
		}
		resolvedLabel, err := label.Resolve(versionlessLabelResolver{}, canonicalPackage.GetCanonicalRepo(), apparentLabel)
		if err != nil {
			return nil, err
		}
		canonicalLabel, err := resolvedLabel.AsCanonical()
		if err != nil {
			return nil, err
		}
		globals, err := l.load(thread, canonicalLabel, "")
		if err != nil {
			return nil, err
		}
		value, ok := globals[imp.Name]
		if !ok {
			return nil, fmt.Errorf("file %#v does not contain global %#v", canonicalLabel.String(), imp.Name)
		}
		return value, nil
	})
	if err := eval.ExecFile(thread, compile.File(f, m), module); err != nil {
		return nil, err
	}
	l.globals[filename] = module.Globals()
	return module.Globals(), nil
}

// execBuiltinsCoreFile executes a .bzl file of the builtins_core module,
// with additional source code appended to it. It returns the resulting
// globals and the builtins used.
func execBuiltinsCoreFile(t *testing.T, filename, additionalSource string) (*eval.Thread, map[string]eval.Value, map[string]eval.Value) {
	thread := eval.NewThread(t.Context(), eval.Universe())
	thread.SetLocal(model_starlark.LabelResolverKey, versionlessLabelResolver{})
	identifier := uint64(0)
	thread.SetLocal(model_starlark.ReferenceEqualIdentifierGeneratorKey, model_starlark.ReferenceEqualIdentifierGenerator(func() []byte {
		identifier++
		return binary.BigEndian.AppendUint64(nil, identifier)
	}))
	builtins, _ := model_starlark.GetBuiltins[object.LocalReference, model_core.ReferenceMetadata]()
	loader := builtinsLoader{
		builtins: builtins,
		globals:  map[label.CanonicalLabel]map[string]eval.Value{},
	}
	globals, err := loader.load(thread, util.Must(label.NewCanonicalLabel("@@builtins_core+//:"+filename)), additionalSource)
	require.NoError(t, err)
	return thread, globals, builtins
}

// toSlice returns the elements of an iterable Starlark value.
func toSlice(t *testing.T, thread *eval.Thread, v eval.Value) []eval.Value {
	var elements []eval.Value
	var errIter error
	for element := range v.(eval.Iterable).Iterate(thread, &errIter) {
		elements = append(elements, element)
	}
	require.NoError(t, errIter)
	return elements
}
