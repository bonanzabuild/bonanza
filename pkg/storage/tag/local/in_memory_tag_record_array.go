package local

import (
	"bonanza.build/pkg/storage/tag"

	"github.com/buildbarn/bb-storage/pkg/lossymap"
)

type inMemoryTagRecordArray struct {
	lossymap.RecordArray[tag.Key, ValueWithLease, struct{}]
}

// newInMemoryTagRecordArray creates a record array for storing tags in
// memory. Records that were never written are zero-initialized. These
// are reported as invalid, so that they are not mistaken for tags with
// the all-zero key, and so that probing ends once they are reached.
// Written records are never zero, as they reference an object with a
// non-zero size.
func newInMemoryTagRecordArray(entries int) lossymap.RecordArray[tag.Key, ValueWithLease, struct{}] {
	return inMemoryTagRecordArray{
		RecordArray: lossymap.NewSimpleRecordArray[tag.Key, ValueWithLease](entries),
	}
}

func (ra inMemoryTagRecordArray) Get(index uint64, unused struct{}) (lossymap.Record[tag.Key, ValueWithLease], error) {
	record, err := ra.RecordArray.Get(index, unused)
	if err != nil {
		return lossymap.Record[tag.Key, ValueWithLease]{}, err
	}
	if record == (lossymap.Record[tag.Key, ValueWithLease]{}) {
		return lossymap.Record[tag.Key, ValueWithLease]{}, lossymap.ErrRecordInvalidOrExpired
	}
	return record, nil
}
