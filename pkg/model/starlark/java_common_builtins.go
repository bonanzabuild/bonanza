package starlark

import (
	"errors"
	"fmt"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/starlark/unpack"
	"bonanza.build/pkg/storage/object"
)

// javaCommonBuiltinsPath is the name under which the struct returned by
// newJavaCommonBuiltins() is made available. As builtins are written to
// storage by name, the names of the functions it contains need to start
// with it.
const javaCommonBuiltinsPath = "_builtins.internal.java_common_internal_do_not_use."

// newJavaCommonBuiltins returns the functions used by rules_java that
// cannot be implemented in Starlark, as they inspect properties of
// values that are not exposed.
func newJavaCommonBuiltins[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata]() *Struct[TReference, TMetadata] {
	return NewStructFromDict[TReference, TMetadata](nil, map[string]any{
		"check_provider_instances": eval.NewBuiltin(
			javaCommonBuiltinsPath+"check_provider_instances",
			func(thread *eval.Thread, b *eval.Builtin, args eval.Args) (eval.Value, error) {
				var providers []eval.Value
				var what string
				var providerType *Provider[TReference, TMetadata]
				if err := eval.UnpackArgs(
					thread, b.Name(), args,
					"providers", unpack.Bind(&providers, unpack.List(unpack.Any)),
					"what", unpack.Bind(&what, unpack.String),
					"provider_type", unpack.Bind(&providerType, unpack.Type[*Provider[TReference, TMetadata]]("provider")),
				); err != nil {
					return nil, err
				}
				if providerType.Identifier == nil {
					return nil, errors.New("provider_type does not have a name")
				}
				for i, v := range providers {
					got := v.Type()
					if s, ok := v.(*Struct[TReference, TMetadata]); ok {
						if identifier, err := s.GetProviderIdentifier(); err == nil {
							if identifier == *providerType.Identifier {
								continue
							}
							got = identifier.GetStarlarkIdentifier().String()
						}
					}
					return nil, fmt.Errorf("at index %d of %s, got element of type %s, want %s", i, what, got, providerType.Identifier.GetStarlarkIdentifier().String())
				}
				return eval.None, nil
			},
		),
		"target_kind": eval.NewBuiltin(
			javaCommonBuiltinsPath+"target_kind",
			func(thread *eval.Thread, b *eval.Builtin, args eval.Args) (eval.Value, error) {
				var target eval.Value
				if err := eval.UnpackArgs(
					thread, b.Name(), args,
					"target", unpack.Bind(&target, unpack.Any),
				); err != nil {
					return nil, err
				}
				tr, ok := target.(*TargetReference[TReference, TMetadata])
				if !ok {
					return eval.String(""), nil
				}
				if tr.configured == nil {
					return nil, errors.New("target is not configured")
				}
				return eval.String(tr.configured.ruleKind), nil
			},
		),
	})
}
