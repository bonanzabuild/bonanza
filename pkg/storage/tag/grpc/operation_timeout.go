package grpc

import (
	"context"
	"math"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
)

// operationTimeoutGranularity is the granularity at which the timeouts
// of operations sent over ResolveTags() and UpdateTags() are rounded.
const operationTimeoutGranularity = time.Second

// getOperationTimeout returns the timeout to attach to an operation
// sent over ResolveTags() or UpdateTags(). Streams outlive individual
// operations, so the deadline of the caller is sent along with every
// operation, allowing the server to stop processing it once the caller
// is no longer waiting.
//
// The timeout is rounded up to a whole number of seconds, so that the
// server never gives up on an operation before its caller does, even
// though it starts counting once it receives the operation. Whole
// seconds also don't reveal when the caller started waiting. Deadlines
// that have already passed are sent as a zero timeout, causing the
// server to fail the operation immediately.
func getOperationTimeout(ctx context.Context) *durationpb.Duration {
	deadline, ok := ctx.Deadline()
	if !ok {
		return nil
	}
	return durationpb.New(roundUpOperationTimeout(time.Until(deadline)))
}

func roundUpOperationTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return 0
	}
	if remainder := timeout % operationTimeoutGranularity; remainder != 0 {
		if timeout > math.MaxInt64-operationTimeoutGranularity {
			return timeout - remainder
		}
		timeout += operationTimeoutGranularity - remainder
	}
	return timeout
}
