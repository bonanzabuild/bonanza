package analysis

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/model/chunking"
	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_starlark "bonanza.build/pkg/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"
	"github.com/buildbarn/bb-storage/pkg/util"

	"github.com/stretchr/testify/require"
)

func TestTemplateDict(t *testing.T) {
	thread := eval.NewThread(t.Context(), eval.Universe())
	constructor := eval.NewBuiltin("ctx.actions.template_dict", newTemplateDict[object.LocalReference, model_core.CreatedObjectTree])
	value, err := eval.Call(thread, constructor, eval.Args{})
	require.NoError(t, err)
	dict := value.(*templateDict[object.LocalReference, model_core.CreatedObjectTree])

	add, err := dict.Attr(thread, "add")
	require.NoError(t, err)
	addLiteral := func(key, value string) error {
		_, err := eval.Call(thread, add, eval.Args{Positional: []eval.Value{eval.String(key), eval.String(value)}})
		return err
	}
	require.NoError(t, addLiteral("%z%", "last"))
	require.ErrorContains(t, addLiteral("%z%", "duplicate"), `duplicate substitution key "%z%"`)

	patcher := model_core.NewReferencePatcher[model_core.CreatedObjectTree]()
	defer patcher.Discard()
	options := &model_starlark.ValueEncodingOptions[object.LocalReference, model_core.CreatedObjectTree]{
		Context:                  t.Context(),
		ObjectCreators:           model_starlark.NewValueCreators[model_core.CreatedObjectTree](object.SHA256V1ReferenceFormat, model_encoding.NewChainedDeterministicBinaryEncoder(nil)),
		ObjectChunkingParameters: util.Must(chunking.NewParameters(32*1024, 8*32*1024, object.SHA256V1ReferenceFormat)),
	}
	_, err = dict.encode(thread, options, patcher, map[string]eval.Value{"%z%": eval.String("overlap")})
	require.EqualError(t, err, `duplicate substitution key "%z%"`)

	encoded, err := dict.encode(thread, options, patcher, map[string]eval.Value{"%m%": eval.String("100%s"), "%a%": eval.String("")})
	require.NoError(t, err)
	values := make([][2]string, 0, len(encoded))
	for _, substitution := range encoded {
		view := protorecord.ToView(substitution)
		elements := view.GetValues().GetValues().GetList().GetElements()
		require.Equal(t, 1, elements.Len())
		for element := range elements.Values() {
			values = append(values, [2]string{string(view.GetNeedle()), string(element.GetLeaf().GetStr().GetContentsInline())})
		}
	}
	require.Equal(t, [][2]string{{"%a%", ""}, {"%m%", "100%s"}, {"%z%", "last"}}, values)
	require.Len(t, dict.entries, 1)
}
