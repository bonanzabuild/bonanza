// Package bar implements Bonanza Archives (BAR): files that contain a
// single object and all objects that are reachable from it. See
// docs/bar_file_format.md for a description of the file format.
package bar

import (
	"encoding/binary"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// magic holds the first four bytes of every archive. The last
	// byte is the version of the file format.
	magic = "BAR\x01"

	// Offsets of the fields in the header that follow the magic.
	headerReferenceFormatOffset = 4
	headerIndexEntryCountOffset = 8
	headerRootReferenceOffset   = 16

	offsetSizeBytes = 8
)

// header of an archive, which is stored at the start of the file.
type header struct {
	indexEntryCount uint64
	rootReference   object.LocalReference
}

// getHeaderSizeBytes returns the size of the header of an archive,
// which is also the offset at which the first object is stored.
func getHeaderSizeBytes(referenceFormat object.ReferenceFormat) int {
	return headerRootReferenceOffset + referenceFormat.GetReferenceSizeBytes()
}

// getIndexEntrySizeBytes returns the size of a single entry in the
// index of an archive, consisting of a reference and an offset.
func getIndexEntrySizeBytes(referenceFormat object.ReferenceFormat) int {
	return referenceFormat.GetReferenceSizeBytes() + offsetSizeBytes
}

func (h *header) marshal() []byte {
	referenceFormat := h.rootReference.GetReferenceFormat()
	b := make([]byte, 0, getHeaderSizeBytes(referenceFormat))
	b = append(b, magic...)
	b = binary.LittleEndian.AppendUint32(b, uint32(referenceFormat.ToProto()))
	b = binary.LittleEndian.AppendUint64(b, h.indexEntryCount)
	return append(b, h.rootReference.GetRawReference()...)
}

// unmarshalReferenceFormat extracts the reference format from the part
// of the header whose size does not depend on the reference format.
func unmarshalReferenceFormat(b *[headerRootReferenceOffset]byte) (object.ReferenceFormat, error) {
	if string(b[:len(magic)]) != magic {
		return object.ReferenceFormat{}, status.Error(codes.InvalidArgument, "File does not start with the magic of a supported version of the Bonanza Archive format, or was not written completely")
	}
	referenceFormat, err := object.NewReferenceFormat(
		object_pb.ReferenceFormat_Value(binary.LittleEndian.Uint32(b[headerReferenceFormatOffset:])),
	)
	if err != nil {
		return object.ReferenceFormat{}, util.StatusWrap(err, "Invalid reference format")
	}
	return referenceFormat, nil
}
