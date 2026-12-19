package evaluation

import (
	"iter"
	"maps"
	"slices"

	"bonanza.build/pkg/encoding/protorecord"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// HoistedKeys is a set of keys that should be hoisted when storing the
// results of an evaluation. Keys can be identified at multiple levels of
// granularity, as described by KeyReferenceType.
type HoistedKeys struct {
	// The leading 64 bits of the references of the keys, sorted and
	// without any duplicates. Types for which there are no
	// references are absent.
	keyReferences map[model_evaluation_pb.KeyReferenceType][]uint64
}

// NewHoistedKeys creates a set of keys that should be hoisted. For every
// type of reference, it takes a list of the leading 64 bits of the
// references of the keys, interpreted as little-endian integers. These
// may be unsorted and contain duplicates.
func NewHoistedKeys(keyReferences map[model_evaluation_pb.KeyReferenceType][]uint64) *HoistedKeys {
	hk := &HoistedKeys{
		keyReferences: make(map[model_evaluation_pb.KeyReferenceType][]uint64, len(keyReferences)),
	}
	for keyReferenceType, references := range keyReferences {
		if len(references) > 0 {
			sortedReferences := slices.Clone(references)
			slices.Sort(sortedReferences)
			hk.keyReferences[keyReferenceType] = slices.Compact(sortedReferences)
		}
	}
	return hk
}

// NewHoistedKeysFromView creates a set of keys that should be hoisted
// from its message representation. The resulting set does not refer to
// the message.
//
// Messages that are not in canonical form are rejected, so that sets
// containing the same references are always stored identically. If they
// contain types of references that are not supported, they are rejected
// as well. Keys would otherwise silently not be hoisted.
func NewHoistedKeysFromView(m model_evaluation_pb.HoistedKeysView) (*HoistedKeys, error) {
	hk := &HoistedKeys{
		keyReferences: map[model_evaluation_pb.KeyReferenceType][]uint64{},
	}
	var previousType model_evaluation_pb.KeyReferenceType
	for i, class := range m.GetClasses().All() {
		keyReferenceType := class.GetKeyReferenceType()
		if _, ok := model_evaluation_pb.KeyReferenceType_name[int32(keyReferenceType)]; !ok {
			return nil, status.Errorf(codes.InvalidArgument, "Class at index %d has unknown key reference type %d", i, int32(keyReferenceType))
		}
		if i > 0 && keyReferenceType <= previousType {
			return nil, status.Errorf(codes.InvalidArgument, "Key reference type of class at index %d is not higher than the one before it", i)
		}
		previousType = keyReferenceType

		references := slices.Collect(class.GetKeyReferences().Values())
		if len(references) == 0 {
			return nil, status.Errorf(codes.InvalidArgument, "Class at index %d does not contain any key references", i)
		}
		for j := 1; j < len(references); j++ {
			if references[j] <= references[j-1] {
				return nil, status.Errorf(codes.InvalidArgument, "Key reference at index %d of class at index %d is not higher than the one before it", j, i)
			}
		}
		hk.keyReferences[keyReferenceType] = references
	}
	return hk, nil
}

// ToBuilder returns the message representation of the set.
func (hk *HoistedKeys) ToBuilder() *model_evaluation_pb.HoistedKeysBuilder {
	classes := make([]protorecord.Built[model_evaluation_pb.HoistedKeys_ClassView], 0, len(hk.keyReferences))
	for _, keyReferenceType := range slices.Sorted(maps.Keys(hk.keyReferences)) {
		classes = append(classes, (&model_evaluation_pb.HoistedKeys_ClassBuilder{}).
			SetKeyReferenceType(keyReferenceType).
			SetKeyReferences(protorecord.BuildRepeatedInt(hk.keyReferences[keyReferenceType]...)).
			Build())
	}
	return (&model_evaluation_pb.HoistedKeysBuilder{}).
		SetClasses(protorecord.BuildRepeatedMessage(classes...))
}

// All iterates over all references contained in the set, and their types.
// These are sorted by type, followed by reference.
func (hk *HoistedKeys) All() iter.Seq2[model_evaluation_pb.KeyReferenceType, uint64] {
	return func(yield func(model_evaluation_pb.KeyReferenceType, uint64) bool) {
		for _, keyReferenceType := range slices.Sorted(maps.Keys(hk.keyReferences)) {
			for _, keyReference := range hk.keyReferences[keyReferenceType] {
				if !yield(keyReferenceType, keyReference) {
					return
				}
			}
		}
	}
}

// HasType returns whether the set contains any references of a given
// type. If not, there is no need to compute references of this type.
func (hk *HoistedKeys) HasType(keyReferenceType model_evaluation_pb.KeyReferenceType) bool {
	_, ok := hk.keyReferences[keyReferenceType]
	return ok
}

// Contains returns whether the set contains a reference of a given type.
// A key should be hoisted if this holds for any of its references.
func (hk *HoistedKeys) Contains(keyReferenceType model_evaluation_pb.KeyReferenceType, keyReference uint64) bool {
	_, ok := slices.BinarySearch(hk.keyReferences[keyReferenceType], keyReference)
	return ok
}
