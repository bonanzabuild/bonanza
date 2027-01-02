package operationstream

import (
	"context"
	"io"
	"runtime"
	"sync"

	object_pb "bonanza.build/pkg/proto/storage/object"

	"github.com/buildbarn/bb-storage/pkg/program"
	"github.com/buildbarn/bb-storage/pkg/util"

	status_pb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ClientResult is the result of an operation, as received by the
// client.
type ClientResult interface {
	GetOperationIndex() uint64
	GetError() *status_pb.Status
}

// ClientProtocol describes the messages of a stream of operations, as
// they are sent and received by Client.
type ClientProtocol[TKey, TRequest, TResponse any, TOperation proto.Message, TResult ClientResult] interface {
	// OpenStream creates a new stream.
	OpenStream(ctx context.Context) (grpc.BidiStreamingClient[TRequest, TResponse], error)

	// NewHandshake creates the first message of a stream, which
	// applies to all operations sent over it.
	NewHandshake(key TKey) *TRequest

	// NewPerformOperationsRequest creates a message containing
	// operations.
	NewPerformOperationsRequest(leaseValidationContext *object_pb.LeaseValidationContext, operations []TOperation) *TRequest

	// GetResults returns the results contained in a message
	// received from the server.
	GetResults(response *TResponse) []TResult

	// GetMaximumMessageSizeBytes returns the size that messages
	// containing multiple operations of a stream should not exceed.
	GetMaximumMessageSizeBytes(key TKey) int
}

// Client of a bidirectional stream of operations. Operations are sent
// over one stream per key, which is created when needed and sent a
// handshake that is derived from the key. Operations are sent as soon
// as possible. Operations that are issued while previous ones are being
// sent are combined into a single message.
//
// If a stream fails, all operations that were issued over it fail, and
// a new stream is created for subsequent operations.
//
// TODO: Streams are only ended when they fail. Servers that are
// configured to stop gracefully thus keep waiting for them, until they
// are terminated forcefully.
type Client[TKey comparable, TRequest, TResponse any, TOperation proto.Message, TResult ClientResult] struct {
	protocol ClientProtocol[TKey, TRequest, TResponse, TOperation, TResult]

	lock    sync.Mutex
	streams map[TKey]*clientStream[TKey, TRequest, TResponse, TOperation, TResult]
}

// NewClient creates a client of a bidirectional stream of operations.
func NewClient[TKey comparable, TRequest, TResponse any, TOperation proto.Message, TResult ClientResult](protocol ClientProtocol[TKey, TRequest, TResponse, TOperation, TResult]) *Client[TKey, TRequest, TResponse, TOperation, TResult] {
	return &Client[TKey, TRequest, TResponse, TOperation, TResult]{
		protocol: protocol,
		streams:  map[TKey]*clientStream[TKey, TRequest, TResponse, TOperation, TResult]{},
	}
}

// PerformOperation sends a single operation over the stream of a key,
// and waits for its result. Results containing an error are converted
// to an error, so that CallWithLeaseValidationContext() can retry
// operations rejected due to an incarnation mismatch.
func (c *Client[TKey, TRequest, TResponse, TOperation, TResult]) PerformOperation(ctx context.Context, key TKey, leaseValidationContext *object_pb.LeaseValidationContext, operation TOperation) (TResult, error) {
	p := &pendingOperation[TOperation, TResult]{
		ctx:                    ctx,
		leaseValidationContext: leaseValidationContext,
		operation:              operation,
		done:                   make(chan struct{}),
	}

	// Queue the operation on the key's stream, creating the stream
	// if none exists. The operation is assigned an index once it is
	// sent, as indices are assigned in the order in which operations
	// are sent.
	c.lock.Lock()
	s, ok := c.streams[key]
	if !ok {
		s = &clientStream[TKey, TRequest, TResponse, TOperation, TResult]{
			client:                  c,
			key:                     key,
			maximumMessageSizeBytes: c.protocol.GetMaximumMessageSizeBytes(key),
			wakeup:                  make(chan struct{}, 1),
			pending:                 map[uint64]*pendingOperation[TOperation, TResult]{},
		}
		c.streams[key] = s
		go s.run()
	}
	s.queue = append(s.queue, p)
	if len(s.queue) == 1 {
		// The sender only waits for a wakeup if the queue is
		// empty.
		select {
		case s.wakeup <- struct{}{}:
		default:
		}
	}
	c.lock.Unlock()

	var badResult TResult
	select {
	case <-p.done:
		if p.err != nil {
			return badResult, p.err
		}
		if errorStatus := p.result.GetError(); errorStatus != nil {
			err := status.ErrorProto(errorStatus)
			if status.Code(err) == codes.OK {
				return badResult, status.Error(codes.Internal, "Server returned an error result without an error code")
			}
			return badResult, err
		}
		return p.result, nil
	case <-ctx.Done():
		// The operation is discarded if it is still queued.
		// Release its contents, as the queue may grow while the
		// stream is being created. If the operation has already
		// been sent, this is harmless, as operations are
		// idempotent.
		c.lock.Lock()
		var noOperation TOperation
		p.operation = noOperation
		c.lock.Unlock()
		return badResult, util.StatusFromContext(ctx)
	}
}

// GetOperationCounts returns the number of operations that are queued,
// and the number of operations for which no result has been received
// yet, including the ones that are queued. It is used by tests to wait
// for operations to be issued.
func (c *Client[TKey, TRequest, TResponse, TOperation, TResult]) GetOperationCounts() (queued, pending int) {
	c.lock.Lock()
	defer c.lock.Unlock()
	for _, s := range c.streams {
		queued += len(s.queue)
		pending += len(s.queue) + len(s.pending)
	}
	return queued, pending
}

// pendingOperation is an operation that has been queued for
// transmission over a stream, and for which no result has been
// received yet.
type pendingOperation[TOperation, TResult any] struct {
	ctx                    context.Context
	leaseValidationContext *object_pb.LeaseValidationContext

	// Protected by the client's lock. Cleared once the caller is no
	// longer waiting.
	operation TOperation

	done   chan struct{}
	result TResult
	err    error
}

// clientStream is the state of a stream that is used by a client.
// Fields other than client, key, maximumMessageSizeBytes and wakeup are
// protected by the client's lock.
type clientStream[TKey comparable, TRequest, TResponse any, TOperation proto.Message, TResult ClientResult] struct {
	client                  *Client[TKey, TRequest, TResponse, TOperation, TResult]
	key                     TKey
	maximumMessageSizeBytes int
	wakeup                  chan struct{}

	// Operations that have been sent, and for which no result has
	// been received yet, keyed by operation index.
	pending            map[uint64]*pendingOperation[TOperation, TResult]
	nextOperationIndex uint64

	// Operations that have not been sent yet.
	queue []*pendingOperation[TOperation, TResult]
}

// run creates the stream, sends the handshake, and sends operations
// and receives their results until the stream fails. All operations
// that are queued or pending then fail.
//
// The stream is created in the background, so that callers respect
// their own deadlines while a connection is being established, and so
// that the client's lock is not held in the meantime. It uses a context
// that is independent of the callers, as it is shared by all
// operations.
//
// Whichever goroutine first observes that the stream fails detaches
// it, so that subsequent operations use a new stream instead of being
// queued on one that is being torn down.
func (s *clientStream[TKey, TRequest, TResponse, TOperation, TResult]) run() {
	protocol := s.client.protocol
	err := program.RunLocal(context.Background(), func(ctx context.Context, siblingsGroup, dependenciesGroup program.Group) error {
		stream, err := protocol.OpenStream(ctx)
		if err != nil {
			s.detach()
			return err
		}

		// Always call Recv() after we're done to ensure
		// resources associated with the stream are cleaned up.
		// This runs after the context is canceled, and after the
		// goroutines sending operations and receiving results
		// have returned.
		dependenciesGroup.Go(func(ctx context.Context, siblingsGroup, dependenciesGroup program.Group) error {
			<-ctx.Done()
			for {
				if _, err := stream.Recv(); err != nil {
					return nil
				}
			}
		})

		if err := stream.Send(protocol.NewHandshake(s.key)); err != nil {
			s.detach()
			if err == io.EOF {
				// The reason of the failure is returned by
				// Recv().
				if _, err := stream.Recv(); err != nil && err != io.EOF {
					return err
				}
				return status.Error(codes.Unavailable, "Server closed the stream")
			}
			return err
		}

		siblingsGroup.Go(func(ctx context.Context, siblingsGroup, dependenciesGroup program.Group) error {
			return s.sendOperations(ctx, stream)
		})
		siblingsGroup.Go(func(ctx context.Context, siblingsGroup, dependenciesGroup program.Group) error {
			err := s.receiveResults(stream)
			s.detach()
			return err
		})
		return nil
	})

	err = util.StatusWrap(err, "Stream of operations failed")
	c := s.client
	c.lock.Lock()
	for _, p := range s.pending {
		p.err = err
		close(p.done)
	}
	for _, p := range s.queue {
		p.err = err
		close(p.done)
	}
	s.pending = nil
	s.queue = nil
	c.lock.Unlock()
}

// sendOperations sends messages containing queued operations, until
// the context is canceled or sending fails.
func (s *clientStream[TKey, TRequest, TResponse, TOperation, TResult]) sendOperations(ctx context.Context, stream grpc.BidiStreamingClient[TRequest, TResponse]) error {
	c := s.client
	for {
		select {
		case <-s.wakeup:
		case <-ctx.Done():
			return nil
		}

		for {
			// Let goroutines that are about to queue
			// operations do so first, so that they are sent
			// in the same message.
			runtime.Gosched()

			// Combine queued operations that use the same
			// lease validation context into a single
			// message, keeping it below the maximum size,
			// unless it consists of a single operation.
			c.lock.Lock()
			var leaseValidationContext *object_pb.LeaseValidationContext
			var operations []TOperation
			sizeBytes := 0
			for len(s.queue) > 0 {
				p := s.queue[0]
				if p.ctx.Err() != nil {
					// Caller is no longer waiting.
					s.queue = s.queue[1:]
					continue
				}
				operationSizeBytes := proto.Size(p.operation)
				if len(operations) > 0 && (p.leaseValidationContext != leaseValidationContext ||
					sizeBytes+operationSizeBytes > s.maximumMessageSizeBytes) {
					break
				}
				s.queue = s.queue[1:]
				s.pending[s.nextOperationIndex] = p
				s.nextOperationIndex++
				leaseValidationContext = p.leaseValidationContext
				operations = append(operations, p.operation)
				sizeBytes += operationSizeBytes
			}
			if len(s.queue) == 0 {
				// Release the memory of the backing array.
				s.queue = nil
			}
			c.lock.Unlock()
			if len(operations) == 0 {
				break
			}

			// The message is sent before indices are
			// assigned to operations of the next message, so
			// that the server assigns the same indices.
			if err := stream.Send(c.protocol.NewPerformOperationsRequest(leaseValidationContext, operations)); err != nil {
				s.detach()
				if err == io.EOF {
					// The reason of the failure is
					// returned by Recv().
					return nil
				}
				return err
			}
		}
	}
}

// receiveResults receives results of operations from the stream, until
// the stream fails or the server returns an invalid result.
func (s *clientStream[TKey, TRequest, TResponse, TOperation, TResult]) receiveResults(stream grpc.BidiStreamingClient[TRequest, TResponse]) error {
	c := s.client
	for {
		response, err := stream.Recv()
		if err != nil {
			if err == io.EOF {
				return status.Error(codes.Unavailable, "Server closed the stream")
			}
			return err
		}

		c.lock.Lock()
		for _, result := range c.protocol.GetResults(response) {
			operationIndex := result.GetOperationIndex()
			p, ok := s.pending[operationIndex]
			if !ok {
				c.lock.Unlock()
				return status.Errorf(codes.Internal, "Server returned a result for operation with index %d, which is not pending", operationIndex)
			}
			delete(s.pending, operationIndex)
			p.result = result
			close(p.done)
		}
		c.lock.Unlock()
	}
}

// detach ensures that no further operations are queued on the stream.
// Subsequent operations cause a new stream to be created.
func (s *clientStream[TKey, TRequest, TResponse, TOperation, TResult]) detach() {
	c := s.client
	c.lock.Lock()
	if c.streams[s.key] == s {
		delete(c.streams, s.key)
	}
	c.lock.Unlock()
}
