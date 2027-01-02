package operationstream

import (
	"context"
	"io"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/buildbarn/bb-storage/pkg/util"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Result of an operation, which is returned to the client together
// with the index of the operation.
type Result interface {
	proto.Message
	SetOperationIndex(uint64)
}

// Operations performs the operations sent over a single stream. It is
// returned by the function that processes the handshake of the stream.
type Operations[TRequest, TOperation any, TResult Result] interface {
	// Get returns the operations contained in a message sent by the
	// client after the handshake. If the message is invalid, err is
	// set, and the stream is terminated. If the operations can't be
	// performed (e.g., because the lease validation context is
	// invalid), operationsErr is set, and all of the operations fail.
	Get(request TRequest) (operations []TOperation, operationsErr, err error)

	// Perform a single operation.
	Perform(ctx context.Context, operation TOperation) (TResult, error)

	// NewErrorResult creates the result of an operation that failed.
	NewErrorResult(err *status.Status) TResult

	// GetMaximumMessageSizeBytes returns the size that messages
	// containing multiple results should not exceed.
	GetMaximumMessageSizeBytes() int
}

// Serve implements the server side of a bidirectional stream of
// operations, such as bonanza.storage.object.Uploader.UploadObjects().
// The client first sends a handshake, which is processed by
// processHandshake. It then sends any number of messages containing
// operations. Operations are implicitly assigned consecutive indices,
// starting at zero, in the order in which they are sent. The server
// sends the result of every operation once it has completed, together
// with its index.
//
// Every operation holds a unit of slots from the moment it is received,
// until its result has been sent. The semaphore may be shared by all
// streams, and with other users of the resources that operations
// consume.
//
// Results that complete while previous ones are being sent are combined
// into a single message.
func Serve[TRequest, TResponse, TOperation any, TResult Result](
	stream grpc.BidiStreamingServer[TRequest, TResponse],
	slots *semaphore.Weighted,
	processHandshake func(request *TRequest) (Operations[*TRequest, TOperation, TResult], error),
	newResponse func(results []TResult) *TResponse,
) error {
	request, err := stream.Recv()
	if err != nil {
		if err == io.EOF {
			return status.Error(codes.InvalidArgument, "Did not receive initial message from client")
		}
		return err
	}
	operations, err := processHandshake(request)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()

	results := results[TResult]{
		wakeup: make(chan struct{}, 1),
		slots:  slots,
	}
	sendErr := make(chan error, 1)
	go func() {
		err := results.sendAll(ctx, func(r []TResult) error {
			return stream.Send(newResponse(r))
		}, operations.GetMaximumMessageSizeBytes())
		if err != nil {
			cancel()
		}
		sendErr <- err
	}()

	var workersWait sync.WaitGroup
	receiveErr := receiveOperations(ctx, stream, operations, &results, &workersWait)
	if receiveErr != nil {
		cancel()
	}
	workersWait.Wait()
	results.close()
	err = <-sendErr

	// Release the slots of operations whose results could not be
	// sent, as they would otherwise be unavailable to other
	// streams.
	results.releaseUnsentSlots()

	if receiveErr != nil {
		return receiveErr
	}
	return err
}

// receiveOperations receives operations from a stream and hands them to
// a pool of workers, until the client closes its side of the stream.
// Workers are started on demand and are kept until the stream ends, so
// that operations don't each pay for creating a goroutine and growing
// its stack.
//
// Every operation holds a slot from the moment it is received until
// its result has been sent. If all slots are taken, no further messages
// are read from the stream, causing gRPC's flow control to make the
// client wait. Counting results that have not been sent ensures that a
// client that does not read results can't make the server buffer them
// without bound.
//
// A worker is only started if the stream holds more slots than there
// are workers. As every operation that is being performed holds a slot,
// this guarantees that an existing worker will pick up the operation
// otherwise. The number of workers of a stream is thus bounded by the
// capacity of the semaphore.
func receiveOperations[TRequest, TResponse, TOperation any, TResult Result](ctx context.Context, stream grpc.BidiStreamingServer[TRequest, TResponse], operations Operations[*TRequest, TOperation, TResult], results *results[TResult], workersWait *sync.WaitGroup) error {
	indexedOperations := make(chan indexedOperation[TOperation])
	defer close(indexedOperations)
	perform := func(o indexedOperation[TOperation]) TResult {
		result, err := operations.Perform(ctx, o.operation)
		if err != nil {
			result = operations.NewErrorResult(status.Convert(err))
		}
		result.SetOperationIndex(o.index)
		return result
	}

	var workersCount int64
	var nextOperationIndex uint64
	for {
		request, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		requestOperations, operationsErr, err := operations.Get(request)
		if err != nil {
			return err
		}

		if operationsErr != nil {
			errorStatus := status.Convert(operationsErr)
			for range requestOperations {
				if err := results.acquireSlot(ctx); err != nil {
					return err
				}
				result := operations.NewErrorResult(errorStatus)
				result.SetOperationIndex(nextOperationIndex)
				results.add(result)
				nextOperationIndex++
			}
			continue
		}

		for _, operation := range requestOperations {
			if err := results.acquireSlot(ctx); err != nil {
				return err
			}
			o := indexedOperation[TOperation]{
				index:     nextOperationIndex,
				operation: operation,
			}
			nextOperationIndex++

			// Hand the operation to an idle worker, or start a
			// new one if the limit has not been reached yet.
			select {
			case indexedOperations <- o:
				continue
			default:
			}
			if workersCount < results.getSlotsHeld() {
				workersCount++
				workersWait.Add(1)
				go func() {
					results.add(perform(o))
					for o := range indexedOperations {
						results.add(perform(o))
					}
					workersWait.Done()
				}()
				continue
			}
			select {
			case indexedOperations <- o:
			case <-ctx.Done():
				return util.StatusFromContext(ctx)
			}
		}
	}
}

// indexedOperation is an operation received through a stream, together
// with the index that was implicitly assigned to it.
type indexedOperation[TOperation any] struct {
	index     uint64
	operation TOperation
}

// results holds the results of operations received through a stream
// that have completed, but have not been sent to the client yet.
type results[TResult Result] struct {
	lock    sync.Mutex
	results []TResult
	closed  bool
	wakeup  chan struct{}

	// Slots shared by all streams. Every operation holds a slot from
	// the moment it is received, until its result has been sent.
	// slotsAcquired is only accessed by the goroutine receiving
	// operations, while slotsReleased is only modified by the
	// goroutine sending results.
	slots         *semaphore.Weighted
	slotsAcquired int64
	slotsReleased atomic.Int64
}

// acquireSlot waits until a slot of the semaphore shared by all
// streams is available, and acquires it.
func (r *results[TResult]) acquireSlot(ctx context.Context) error {
	if err := util.AcquireSemaphore(ctx, r.slots, 1); err != nil {
		return err
	}
	r.slotsAcquired++
	return nil
}

// getSlotsHeld returns the number of slots held by the stream. It may
// only be called by the goroutine receiving operations. The value may
// be lower than the actual number of slots held, but never higher, as
// slots are counted as released before they are actually released.
func (r *results[TResult]) getSlotsHeld() int64 {
	return r.slotsAcquired - r.slotsReleased.Load()
}

func (r *results[TResult]) add(result TResult) {
	r.lock.Lock()
	r.results = append(r.results, result)
	r.lock.Unlock()
	r.wake()
}

// close indicates that no further results will be added.
func (r *results[TResult]) close() {
	r.lock.Lock()
	r.closed = true
	r.lock.Unlock()
	r.wake()
}

func (r *results[TResult]) wake() {
	select {
	case r.wakeup <- struct{}{}:
	default:
	}
}

// sendAll sends results to the client as they are added, until
// close() is called. Results that are added while previous ones are
// being sent are combined into a single message, which is kept below
// maximumMessageSizeBytes, unless it consists of a single result.
func (r *results[TResult]) sendAll(ctx context.Context, send func([]TResult) error, maximumMessageSizeBytes int) error {
	for {
		select {
		case <-r.wakeup:
		case <-ctx.Done():
			return util.StatusFromContext(ctx)
		}

		// Let workers that are about to complete operations add
		// their results first, so that they are sent in the same
		// message.
		runtime.Gosched()

		r.lock.Lock()
		results, closed := r.results, r.closed
		r.results = nil
		r.lock.Unlock()

		for len(results) > 0 {
			count, sizeBytes := 1, proto.Size(results[0])
			for count < len(results) {
				resultSizeBytes := proto.Size(results[count])
				if sizeBytes+resultSizeBytes > maximumMessageSizeBytes {
					break
				}
				sizeBytes += resultSizeBytes
				count++
			}
			if err := send(results[:count]); err != nil {
				return err
			}
			r.slotsReleased.Add(int64(count))
			r.slots.Release(int64(count))
			results = results[count:]
		}
		if closed {
			return nil
		}
	}
}

// releaseUnsentSlots releases the slots of operations whose results
// have not been sent. It may only be called after the goroutines
// receiving operations and sending results have both returned.
func (r *results[TResult]) releaseUnsentSlots() {
	r.slots.Release(r.slotsAcquired - r.slotsReleased.Load())
}
