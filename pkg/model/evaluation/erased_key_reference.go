package evaluation

import (
	"encoding/binary"
	"slices"

	"bonanza.build/pkg/encoding/protorecord"
	model_core "bonanza.build/pkg/model/core"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	"bonanza.build/pkg/storage/object"
)

// topLevelAnyValueFieldNumber is the field number of
// bonanza.model.core.TopLevelAny.value, which holds the payload of a
// key.
const topLevelAnyValueFieldNumber = 2

// Field numbers of bonanza.model.core.DecodableReference.
const (
	decodableReferenceReferenceFieldNumber          = 1
	decodableReferenceDecodingParametersFieldNumber = 2
)

// byteRange is a part of a marshaled message.
type byteRange struct {
	offset    int
	sizeBytes int
}

// appendDecodingParametersOfRecord appends the locations of the decoding
// parameters of all bonanza.model.core.DecodableReference messages
// contained in a record. As the schema of the record is not known, any
// message that consists of just a link and a value having the same field
// numbers is assumed to be a DecodableReference. The record must have
// been validated.
func appendDecodingParametersOfRecord(dst []byteRange, r protorecord.Region, offset int) []byteRange {
	fieldsCount := 0
	hasReference := false
	var decodingParameters byteRange
	protorecord.ForEachRecordField(r, offset, func(num protorecord.FieldNumber, payload protorecord.Region, payloadOffset int, layout protorecord.FieldLayout) {
		fieldsCount++
		switch layout {
		case protorecord.FieldLayoutValueWithoutLinks:
			if num == decodableReferenceDecodingParametersFieldNumber {
				decodingParameters = byteRange{
					offset:    payloadOffset,
					sizeBytes: len(payload.Raw()),
				}
			}
		case protorecord.FieldLayoutLinkOrMessageWithLinks:
			if len(payload.Raw()) != protorecord.LinkSizeBytes {
				dst = appendDecodingParametersOfRecord(dst, payload, payloadOffset)
			} else if num == decodableReferenceReferenceFieldNumber {
				hasReference = true
			}
		case protorecord.FieldLayoutListOfFlaggedElements:
			protorecord.ForEachListElement(payload, payloadOffset, func(element protorecord.Region, elementOffset int) {
				dst = appendDecodingParametersOfRecord(dst, element, elementOffset)
			})
		}
	})
	if fieldsCount == 2 && hasReference && decodingParameters.sizeBytes > 0 {
		dst = append(dst, decodingParameters)
	}
	return dst
}

// ErasedKeyReference identifies one or more keys that only differ in the
// objects they reference. It can be obtained by calling
// GetErasedKeyReference().
//
// It consists of the first eight bytes of the reference, interpreted as
// a little-endian integer.
type ErasedKeyReference uint64

// GetErasedKeyReference returns the reference that a key would have
// after erasing all links contained in the key and removing its outgoing
// references. This causes keys that only differ in the objects they
// reference to be identified by the same value.
//
// Decoding parameters that are stored next to links are erased as well.
// If objects are encrypted, these depend on the contents of the object.
// Keys would otherwise still have different values.
//
// This can be used to match up keys of different evaluations. How a key
// behaves tends to depend on the kind of key and its other properties,
// and not on the contents of objects it references. For example, keys of
// targets that only differ in their configuration behave the same.
//
// For keys that don't have any outgoing references, the value is derived
// from the reference of the key itself.
func GetErasedKeyReference[TReference object.BasicReference](
	key model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, TReference],
	referenceFormat object.ReferenceFormat,
) (ErasedKeyReference, error) {
	raw := key.Message.Raw()
	if degree := key.OutgoingReferences.GetDegree(); degree > 0 {
		// Links are stored as indices into the list of outgoing
		// references. As outgoing references are sorted, the
		// indices depend on the references themselves. Set
		// all of them to zero.
		//
		// The payload of the key has not been validated, as
		// its type is not known. Records are self-describing
		// with regards to which fields contain links, meaning
		// they can be located without knowing the type. If the
		// payload is malformed, leave the key as is.
		var linkSlots []protorecord.LinkSlot
		var decodingParameters []byteRange
		protorecord.ForEachRecordField(key.Message.Region(), 0, func(num protorecord.FieldNumber, payload protorecord.Region, payloadOffset int, layout protorecord.FieldLayout) {
			if num == topLevelAnyValueFieldNumber &&
				layout == protorecord.FieldLayoutValueWithoutLinks &&
				len(payload.Raw()) > protorecord.LinkSizeBytes &&
				protorecord.ValidateLinksOfLayout(payload, protorecord.FieldLayoutLinkOrMessageWithLinks, protorecord.DefaultMaximumDepth, degree) == nil {
				linkSlots = protorecord.AppendRecordLinkSlots(linkSlots, payload, payloadOffset)
				decodingParameters = appendDecodingParametersOfRecord(decodingParameters, payload, payloadOffset)
			}
		})
		if len(linkSlots) > 0 {
			raw = slices.Clone(raw)
			for _, linkSlot := range linkSlots {
				clear(raw[linkSlot.Offset:][:protorecord.LinkSizeBytes])
			}
			for _, r := range decodingParameters {
				clear(raw[r.offset:][:r.sizeBytes])
			}
		}
	}
	reference, err := object.NewLocalReferenceFromData(
		referenceFormat,
		object.OutgoingReferencesList[object.LocalReference]{},
		raw,
	)
	if err != nil {
		return 0, err
	}
	return ErasedKeyReference(binary.LittleEndian.Uint64(reference.GetRawReference())), nil
}
