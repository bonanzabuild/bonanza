package flatbacked_test

import (
	"testing"

	"bonanza.build/pkg/storage/object"
	object_flatbacked "bonanza.build/pkg/storage/object/flatbacked"

	"github.com/buildbarn/bb-storage/pkg/lossymap"
	"github.com/stretchr/testify/require"
)

// memoryBlockDevice is a block device backed by a byte slice.
type memoryBlockDevice []byte

func (d memoryBlockDevice) ReadAt(p []byte, off int64) (int, error) {
	return copy(p, d[off:]), nil
}

func (d memoryBlockDevice) WriteAt(p []byte, off int64) (int, error) {
	return copy(d[off:], p), nil
}

func (memoryBlockDevice) Sync() error  { return nil }
func (memoryBlockDevice) Close() error { return nil }

func TestBlockDeviceBackedReferenceLeaseRecordArray(t *testing.T) {
	recordArray := object_flatbacked.NewBlockDeviceBackedReferenceLeaseRecordArray(make(memoryBlockDevice, 10*49))
	reference := object.MustNewSHA256V1LocalReference("8b3bf0fec6bd8e9fa3c9fa41e6ad8a0ad0e0fe7d14b3c4e1c4e1bbd5e1c1f2a3", 1234, 2, 3, 4567)
	record := lossymap.Record[object.LocalReference, object_flatbacked.Lease]{
		RecordKey: lossymap.RecordKey[object.LocalReference]{
			Key:     reference,
			Attempt: 7,
		},
		Value: 1765300000000000000,
	}

	t.Run("RoundTrip", func(t *testing.T) {
		// Records that are written must be read back with the
		// same key, attempt and lease.
		require.NoError(t, recordArray.Put(3, record, 0))
		got, err := recordArray.Get(3, 0)
		require.NoError(t, err)
		require.Equal(t, record, got)
	})

	t.Run("Expired", func(t *testing.T) {
		// Records with leases below the minimum are expired.
		_, err := recordArray.Get(3, record.Value+1)
		require.Equal(t, lossymap.ErrRecordInvalidOrExpired, err)
		_, err = recordArray.Get(3, record.Value)
		require.NoError(t, err)
	})

	t.Run("Empty", func(t *testing.T) {
		// Zero-initialized records are invalid.
		_, err := recordArray.Get(5, 0)
		require.Equal(t, lossymap.ErrRecordInvalidOrExpired, err)
	})
}
