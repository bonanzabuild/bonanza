package tag

import (
	"context"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"
)

// withOperationTimeout applies the timeout of an operation received
// through ResolveTags() or UpdateTags() to the context under which it
// is performed. Streams outlive individual operations, so the deadline
// of the caller is sent along with every operation instead. Canceling
// the operation once it has passed ensures that operations whose
// callers have given up don't occupy slots indefinitely.
func withOperationTimeout(ctx context.Context, timeout *durationpb.Duration) (context.Context, context.CancelFunc, error) {
	if timeout == nil {
		return ctx, func() {}, nil
	}
	if err := timeout.CheckValid(); err != nil {
		return nil, nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid timeout")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout.AsDuration())
	return ctx, cancel, nil
}
