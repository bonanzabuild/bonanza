package btree

import (
	"context"
	"errors"
	"iter"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_parser "bonanza.build/pkg/model/parser"
	list_pb "bonanza.build/pkg/proto/encoding/protorecord/list"
	"bonanza.build/pkg/proto/encoding/protorecord/messagetype"
	model_core_btree_pb "bonanza.build/pkg/proto/model/core/btree"
	"bonanza.build/pkg/storage/object"
)

var errInvalidNode = errors.New("node is neither a leaf nor a parent")

// allLeaves walks over a B-tree and yields all leaves contained in it.
// getChildren is called to obtain the children of every parent node. It
// may return an empty list to skip them.
//
// The function that is returned is kept small enough for the compiler to
// inline it into the loops of callers, as iterating short lists would
// otherwise be measurably slower.
func allLeaves[
	TLeafView messagetype.TemplateArgument[TLeafView],
	TSummaryView messagetype.TemplateArgument[TSummaryView],
	TReference any,
](
	root model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference],
	getChildren func(model_core.Message[model_core_btree_pb.Node_ParentView[TLeafView, TSummaryView], TReference]) (model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference], error),
	errOut *error,
) iter.Seq[model_core.Message[TLeafView, TReference]] {
	type position struct {
		nodes              protorecord.ListCursor
		outgoingReferences object.OutgoingReferences[TReference]
	}
	return func(yield func(model_core.Message[TLeafView, TReference]) bool) {
		stack := []position{{nodes: root.Message.Cursor(), outgoingReferences: root.OutgoingReferences}}
		for len(stack) > 0 {
			top := &stack[len(stack)-1]
			region, ok := top.nodes.Next()
			if !ok {
				stack = stack[:len(stack)-1]
				continue
			}

			// Nearly all nodes only hold a leaf. Obtain it
			// directly, so that the header of the node only
			// needs to be inspected once.
			var leaf TLeafView
			if leafRegion, ok := protorecord.GetOnlyRecordMessage(region, protorecord.FieldNumber(model_core_btree_pb.Node_Leaf_case)); ok {
				leaf = leaf.FromValidatedRegion(leafRegion)
			} else {
				node := model_core_btree_pb.NodeView[TLeafView, TSummaryView]{}.FromValidatedRegion(region)
				switch node.WhichLevel() {
				case model_core_btree_pb.Node_Leaf_case:
					leaf = node.GetLeaf()
				case model_core_btree_pb.Node_Parent_case:
					children, err := getChildren(model_core.NewMessage(node.GetParent(), top.outgoingReferences))
					if err != nil {
						*errOut = err
						return
					}
					if children.Message.IsEmpty() {
						continue
					}
					stack = append(stack, position{nodes: children.Message.Cursor(), outgoingReferences: children.OutgoingReferences})
					continue
				default:
					*errOut = errInvalidNode
					return
				}
			}
			if !yield(model_core.NewMessage(leaf, top.outgoingReferences)) {
				return
			}
		}
	}
}

// AllLeaves can be used to iterate all leaves contained in a B-tree.
//
// If an error occurs during iteration, it is stored in errOut. errOut is
// not modified otherwise, not even when iteration is stopped early. This
// allows callers to wrap the resulting iterator, and store errors in
// errOut that are raised while processing leaves. Callers should
// therefore initialize errOut to nil prior to iteration.
func AllLeaves[
	TLeafView messagetype.TemplateArgument[TLeafView],
	TSummaryView messagetype.TemplateArgument[TSummaryView],
	TReference any,
](
	ctx context.Context,
	reader model_parser.MessageObjectReader[TReference, list_pb.ListView[model_core_btree_pb.NodeView[TLeafView, TSummaryView]]],
	root model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference],
	errOut *error,
) iter.Seq[model_core.Message[TLeafView, TReference]] {
	return allLeaves(
		root,
		func(parent model_core.Message[model_core_btree_pb.Node_ParentView[TLeafView, TSummaryView], TReference]) (model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference], error) {
			return model_parser.DereferenceList(
				ctx,
				reader,
				model_core.Nested(parent, parent.Message.GetReference()),
				/* requireNonEmpty = */ true,
			)
		},
		errOut,
	)
}

// AllLeavesSkippingDuplicateParents is identical to AllLeaves(), except
// that it only traverses the first occurrence of a parent object. This
// can be used to traverse structures that contain a large amount of
// redundancy, such as depsets.
//
// Note that this function does not perform deduplication of leaves.
// Only parents are deduplicated.
func AllLeavesSkippingDuplicateParents[
	TLeafView messagetype.TemplateArgument[TLeafView],
	TSummaryView messagetype.TemplateArgument[TSummaryView],
	TReference object.BasicReference,
](
	ctx context.Context,
	reader model_parser.MessageObjectReader[TReference, list_pb.ListView[model_core_btree_pb.NodeView[TLeafView, TSummaryView]]],
	root model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference],
	parentsSeen map[model_core.Decodable[object.LocalReference]]struct{},
	errOut *error,
) iter.Seq[model_core.Message[TLeafView, TReference]] {
	return allLeaves(
		root,
		func(parent model_core.Message[model_core_btree_pb.Node_ParentView[TLeafView, TSummaryView], TReference]) (model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference], error) {
			reference := model_core.Nested(parent, parent.Message.GetReference())
			parentReference, err := model_core.FlattenDecodableReference(reference)
			if err != nil {
				return model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference]{}, err
			}
			key := model_core.CopyDecodable(parentReference, parentReference.Value.GetLocalReference())
			if _, ok := parentsSeen[key]; ok {
				return model_core.Message[protorecord.RepeatedMessage[model_core_btree_pb.NodeView[TLeafView, TSummaryView]], TReference]{}, nil
			}
			parentsSeen[key] = struct{}{}
			return model_parser.DereferenceList(
				ctx,
				reader,
				reference,
				/* requireNonEmpty = */ true,
			)
		},
		errOut,
	)
}
