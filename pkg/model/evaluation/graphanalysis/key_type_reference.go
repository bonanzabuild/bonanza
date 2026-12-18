package graphanalysis

import (
	"encoding/binary"

	model_core "bonanza.build/pkg/model/core"
	messagetype_pb "bonanza.build/pkg/proto/encoding/protorecord/messagetype"
	"bonanza.build/pkg/storage/object"
)

// KeyTypeReference identifies the type of a key. It can be used to
// determine which keys have the same type.
//
// It consists of the first eight bytes of the reference of the type,
// interpreted as a little-endian integer.
type KeyTypeReference uint64

// NewKeyTypeReference computes the reference of the type of a key. As
// types can't be obtained from references, tools that need to display
// them should call this function for all types of keys that they know.
func NewKeyTypeReference(keyType messagetype_pb.TypeView, referenceFormat object.ReferenceFormat) (KeyTypeReference, error) {
	reference, err := model_core.ComputeTopLevelMessageReference(
		model_core.NewSimpleTopLevelMessage[object.LocalReference](keyType),
		referenceFormat,
	)
	if err != nil {
		return 0, err
	}
	return KeyTypeReference(binary.LittleEndian.Uint64(reference.GetRawReference())), nil
}
