package grpc

import (
	"bonanza.build/pkg/storage/object"
)

// GetBatchingUploaderQueueLength returns the number of operations that
// are queued by an uploader created by NewBatchingUploader(), but not
// yet sent.
func GetBatchingUploaderQueueLength(u object.Uploader[object.GlobalReference, []byte]) int {
	bu := u.(*batchingUploader)
	bu.lock.Lock()
	defer bu.lock.Unlock()
	return len(bu.queue)
}
