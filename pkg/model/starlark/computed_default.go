package starlark

import (
	"errors"
	"fmt"

	pg_label "bonanza.build/pkg/label"
	model_core "bonanza.build/pkg/model/core"
	model_starlark_pb "bonanza.build/pkg/proto/model/starlark"
	"bonanza.build/pkg/starlark/eval"
	"bonanza.build/pkg/storage/object"
)

// IsComputedDefault returns whether the default value of an attribute is
// a function that computes the value of a label attribute from the
// values of other attributes of the same target.
func IsComputedDefault(attr model_starlark_pb.AttrView) bool {
	return attr.GetDefault().WhichKind() == model_starlark_pb.Value_Function_case
}

// ComputeDefaultAttrValuePart calls the function that was provided as
// the default value of a label attribute. The names of the function's
// parameters are the names of the attributes whose values it receives.
//
// The labels that are returned by the function are converted using
// labelCreator. If the function returns None, label attributes are set
// to None, while lists and dicts are empty.
func ComputeDefaultAttrValuePart[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata](
	thread *eval.Thread,
	attr model_starlark_pb.AttrView,
	function eval.Function,
	attrValues map[string]any,
	labelCreator func(pg_label.ResolvedLabel) (eval.Value, error),
) (AttrValuePart, error) {
	funcode, err := function.Funcode(thread)
	if err != nil {
		return AttrValuePart{}, err
	}
	parameterNames := funcode.Locals[:funcode.NumParams]
	args := make([]eval.Value, 0, len(parameterNames))
	for _, name := range parameterNames {
		value, ok := attrValues[name]
		if !ok {
			return AttrValuePart{}, fmt.Errorf("computed default value depends on attr %#v, which does not exist, has a computed default value itself, or is a label attr that uses select()", name)
		}
		args = append(args, value.(eval.Value))
	}
	result, err := eval.Call(thread, function, eval.Args{Positional: args})
	if err != nil {
		return AttrValuePart{}, err
	}

	createLabel := func(v eval.Value) (eval.Value, error) {
		l, ok := v.(Label[TReference, TMetadata])
		if !ok {
			return nil, fmt.Errorf("computed default value: got %s, want Label", v.Type())
		}
		return labelCreator(l.value)
	}
	createString := func(v eval.Value) (eval.Value, error) {
		if _, ok := v.(eval.String); !ok {
			return nil, fmt.Errorf("computed default value: got %s, want string", v.Type())
		}
		return v, nil
	}
	switch attr.WhichType() {
	case model_starlark_pb.Attr_Label_case:
		if result == eval.None {
			return AttrValuePart{scalar: eval.None}, nil
		}
		target, err := createLabel(result)
		if err != nil {
			return AttrValuePart{}, err
		}
		return AttrValuePart{scalar: target}, nil
	case model_starlark_pb.Attr_LabelList_case:
		part := AttrValuePart{kind: attrValuePartKindList}
		if result == eval.None {
			return part, nil
		}
		list, ok := result.(eval.List)
		if !ok {
			return AttrValuePart{}, fmt.Errorf("computed default value: got %s, want list", result.Type())
		}
		var errIter error
		for element := range list.Iterate(thread, &errIter) {
			target, err := createLabel(element)
			if err != nil {
				return AttrValuePart{}, err
			}
			part.elements = append(part.elements, target)
		}
		return part, errIter
	case model_starlark_pb.Attr_LabelKeyedStringDict_case:
		return computeDefaultDict(thread, result, createLabel, createString)
	case model_starlark_pb.Attr_StringKeyedLabelDict_case:
		return computeDefaultDict(thread, result, createString, createLabel)
	default:
		return AttrValuePart{}, errors.New("computed default values are only supported for label attrs")
	}
}

func computeDefaultDict(thread *eval.Thread, result eval.Value, createKey, createValue func(eval.Value) (eval.Value, error)) (AttrValuePart, error) {
	part := AttrValuePart{kind: attrValuePartKindDict}
	if result == eval.None {
		return part, nil
	}
	dict, ok := result.(eval.Dict)
	if !ok {
		return AttrValuePart{}, fmt.Errorf("computed default value: got %s, want dict", result.Type())
	}
	var errIter error
	for key, value := range dict.Items(thread, &errIter) {
		createdKey, err := createKey(key)
		if err != nil {
			return AttrValuePart{}, err
		}
		createdValue, err := createValue(value)
		if err != nil {
			return AttrValuePart{}, err
		}
		part.entries = append(part.entries, [2]eval.Value{createdKey, createdValue})
	}
	return part, errIter
}
