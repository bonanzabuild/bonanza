package grpc_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	tag_grpc "bonanza.build/pkg/storage/tag/grpc"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	"go.uber.org/mock/gomock"
)

var testNamespace = util.Must(object.NewNamespace(object_pb.Namespace_builder{
	InstanceName:    "hello/world",
	ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
}.Build()))

// newTestClient creates a gRPC client that connects to whichever
// in-memory listener is stored in the provided pointer.
func newTestClient(t *testing.T, listener *atomic.Pointer[bufconn.Listener]) *grpc.ClientConn {
	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			return listener.Load().DialContext(ctx)
		}),
	)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

// newTestServer starts a gRPC server that listens in memory, and
// returns a connection to it.
func newTestServer(t *testing.T, register func(s *grpc.Server)) *grpc.ClientConn {
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	register(server)
	go server.Serve(listener)
	t.Cleanup(server.Stop)

	var currentListener atomic.Pointer[bufconn.Listener]
	currentListener.Store(listener)
	return newTestClient(t, &currentListener)
}

// newClusterWatermark creates the watermark of a storage shard, and a
// lease validation context that it accepts.
func newClusterWatermark() (*object.Watermark, *object_pb.LeaseValidationContext) {
	return object.NewWatermark(clock.SystemClock, time.Minute, []byte("incarnation"), []byte("hash"), func() {}),
		object_pb.LeaseValidationContext_builder{
			Watermark: object_pb.Watermark_builder{
				ObtainedAt: timestamppb.Now(),
			}.Build(),
			IncarnationsHash:    []byte("hash"),
			ExpectedIncarnation: []byte("incarnation"),
		}.Build()
}

type testTag struct {
	key         tag.Key
	signedValue tag.SignedValue
}

func newTestTag(t *testing.T, i byte) testTag {
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	key := tag.Key{
		SignaturePublicKey: [ed25519.PublicKeySize]byte(publicKey),
		Hash:               [sha256.Size]byte{i},
	}
	value := tag.Value{
		Reference: object.MustNewSHA256V1LocalReference("1ef1272045cce7d38071c287742edf54ef0c016e78352d2bc8ba11691414c150", 99543, 7, 40, 375665),
		Timestamp: time.Unix(1762284528, 0).UTC(),
	}
	signedValue, err := value.Sign(privateKey, key.Hash)
	require.NoError(t, err)
	return testTag{key: key, signedValue: signedValue}
}

// shardResolver is the resolver of a storage shard, which returns a
// fixed value whose signature has been validated.
type shardResolver struct {
	lock        sync.Mutex
	signedValue tag.SignedValue
}

func (r *shardResolver) set(signedValue tag.SignedValue) {
	r.lock.Lock()
	r.signedValue = signedValue
	r.lock.Unlock()
}

func (r *shardResolver) ResolveTag(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (tag.SignedValue, bool, error) {
	r.lock.Lock()
	defer r.lock.Unlock()
	return r.signedValue, true, nil
}

func TestResolveTags(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	backend := NewMockResolver(ctrl)
	frontendConn := newTestServer(t, func(s *grpc.Server) {
		tag_pb.RegisterResolverServer(s, tag.NewStorageFrontendResolverServer(backend, semaphore.NewWeighted(10)))
	})
	clusterWatermark, leaseValidationContext := newClusterWatermark()
	var shardBackend shardResolver
	shardConn := newTestServer(t, func(s *grpc.Server) {
		tag_pb.RegisterResolverServer(s, tag.NewStorageShardResolverServer(&shardBackend, clusterWatermark, semaphore.NewWeighted(10)))
	})

	// Clients of storage frontends validate signatures, while
	// storage frontends trust storage shards.
	frontendClient := tag_grpc.NewResolver(tag_pb.NewResolverClient(frontendConn))
	leaseValidationContextSource := NewMockLeaseValidationContextSource(ctrl)
	shardClient := tag_grpc.NewStorageShardResolver(tag_pb.NewResolverClient(shardConn), leaseValidationContextSource)

	t.Run("Success", func(t *testing.T) {
		tt := newTestTag(t, 1)
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).Return(tt.signedValue.ToUnvalidated(), true, nil)

		signedValue, complete, err := frontendClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		require.NoError(t, err)
		require.True(t, tt.signedValue.Equal(signedValue))
		require.True(t, complete)
	})

	t.Run("NotFound", func(t *testing.T) {
		// Failures of individual operations are returned as
		// errors, and don't terminate the stream.
		tt := newTestTag(t, 2)
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).Return(tag.UnvalidatedSignedValue{}, false, status.Error(codes.NotFound, "Tag not found"))
		_, _, err := frontendClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		testutil.RequireEqualStatus(t, status.Error(codes.NotFound, "Tag not found"), err)

		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).Return(tt.signedValue.ToUnvalidated(), false, nil)
		_, complete, err := frontendClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		require.NoError(t, err)
		require.False(t, complete)
	})

	t.Run("ConcurrentOperations", func(t *testing.T) {
		// A slow operation should not delay the results of
		// other operations sent over the same stream.
		slow, fast := newTestTag(t, 3), newTestTag(t, 4)
		unblock := make(chan struct{})
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, slow.key, nil).DoAndReturn(
			func(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (tag.UnvalidatedSignedValue, bool, error) {
				select {
				case <-unblock:
					return slow.signedValue.ToUnvalidated(), true, nil
				case <-ctx.Done():
					return tag.UnvalidatedSignedValue{}, false, util.StatusFromContext(ctx)
				}
			},
		)
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, fast.key, nil).Return(fast.signedValue.ToUnvalidated(), true, nil)

		var wg sync.WaitGroup
		var slowErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, slowErr = frontendClient.ResolveTag(ctx, testNamespace, slow.key, nil)
		}()
		_, _, err := frontendClient.ResolveTag(ctx, testNamespace, fast.key, nil)
		close(unblock)
		wg.Wait()
		require.NoError(t, err)
		require.NoError(t, slowErr)
	})

	t.Run("InvalidSignature", func(t *testing.T) {
		// Clients of storage frontends reject values whose
		// signature is invalid.
		tt := newTestTag(t, 5)
		badSignature := *tt.signedValue.GetSignature()
		badSignature[0] ^= 1
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).Return(tag.NewUnvalidatedSignedValue(tt.signedValue.GetValue(), badSignature), true, nil)

		_, _, err := frontendClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		testutil.RequireEqualStatus(t, status.Error(codes.Internal, "Received invalid signed value from server: Invalid signature"), err)
	})

	t.Run("InvalidSignatureFromStorageShard", func(t *testing.T) {
		// Storage shards only return values whose signature
		// they validated. They are not validated again, which
		// is observable by letting the shard return a value
		// that was validated for another key.
		tt, other := newTestTag(t, 6), newTestTag(t, 7)
		leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil)
		shardBackend.set(other.signedValue)

		signedValue, _, err := shardClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		require.NoError(t, err)
		require.True(t, other.signedValue.ToUnvalidated().Equal(signedValue))
	})

	t.Run("IncarnationMismatch", func(t *testing.T) {
		// An operation with a lease validation context for the
		// wrong incarnation fails without terminating the
		// stream, so that it can be retried over it.
		tt := newTestTag(t, 8)
		wrongLeaseValidationContext := object_pb.LeaseValidationContext_builder{
			ExpectedIncarnation: []byte("other incarnation"),
		}.Build()
		gomock.InOrder(
			leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(wrongLeaseValidationContext, nil),
			leaseValidationContextSource.EXPECT().ReportIncarnationMismatch(wrongLeaseValidationContext),
			leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil),
		)
		shardBackend.set(tt.signedValue)

		_, complete, err := shardClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		require.NoError(t, err)
		require.True(t, complete)
	})

	t.Run("Deadline", func(t *testing.T) {
		// Streams outlive operations, so the deadline of the
		// caller is sent along with the operation, rounded up
		// to whole seconds.
		tt := newTestTag(t, 10)
		type backendDeadline struct {
			deadline time.Time
			ok       bool
		}
		backendDeadlines := make(chan backendDeadline, 1)
		backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).DoAndReturn(
			func(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (tag.UnvalidatedSignedValue, bool, error) {
				deadline, ok := ctx.Deadline()
				<-ctx.Done()
				backendDeadlines <- backendDeadline{deadline: deadline, ok: ok}
				return tag.UnvalidatedSignedValue{}, false, util.StatusFromContext(ctx)
			},
		)

		start := time.Now()
		callerCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()
		_, _, err := frontendClient.ResolveTag(callerCtx, testNamespace, tt.key, nil)
		require.Equal(t, codes.DeadlineExceeded, status.Code(err))

		// The server gives up on the operation, freeing its
		// slot, but never before the caller does.
		select {
		case d := <-backendDeadlines:
			require.True(t, d.ok)
			require.False(t, d.deadline.Before(start.Add(100*time.Millisecond)))
			require.True(t, d.deadline.Before(start.Add(10*time.Second)))
		case <-time.After(10 * time.Second):
			t.Fatal("Server did not give up on the operation")
		}
	})

	t.Run("LeaseValidationContextAgainstFrontend", func(t *testing.T) {
		// Storage frontends fail operations of storage
		// frontends that are misconfigured to forward to them.
		tt := newTestTag(t, 9)
		misconfiguredClient := tag_grpc.NewStorageShardResolver(tag_pb.NewResolverClient(frontendConn), leaseValidationContextSource)
		leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil)

		_, _, err := misconfiguredClient.ResolveTag(ctx, testNamespace, tt.key, nil)
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "This server is not a storage shard, and does not accept lease validation contexts"), err)
	})
}

// fakeUpdater is a tag.Updater that records the tags that are updated.
type fakeUpdater struct {
	lock    sync.Mutex
	updates map[tag.Key][]byte
}

func (u *fakeUpdater) UpdateTag(ctx context.Context, namespace object.Namespace, key tag.Key, value tag.SignedValue, lease []byte) error {
	u.lock.Lock()
	defer u.lock.Unlock()
	u.updates[key] = lease
	return nil
}

func TestUpdateTags(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	backend := &fakeUpdater{updates: map[tag.Key][]byte{}}
	clusterWatermark, leaseValidationContext := newClusterWatermark()
	conn := newTestServer(t, func(s *grpc.Server) {
		tag_pb.RegisterUpdaterServer(s, tag.NewUpdaterServer(backend, clusterWatermark, semaphore.NewWeighted(10)))
	})
	leaseValidationContextSource := NewMockLeaseValidationContextSource(ctrl)
	updater := tag_grpc.NewUpdater(tag_pb.NewUpdaterClient(conn), leaseValidationContextSource)

	t.Run("InvalidSignature", func(t *testing.T) {
		// Storage shards validate the signatures of tags
		// before storing them.
		tt := newTestTag(t, 1)
		badSignature := *tt.signedValue.GetSignature()
		badSignature[0] ^= 1
		leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil)
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Invalid signed value: Invalid signature"), updater.UpdateTag(ctx, testNamespace, tt.key, tag.NewUnvalidatedSignedValue(tt.signedValue.GetValue(), badSignature), []byte("lease")))
	})

	t.Run("IncarnationMismatch", func(t *testing.T) {
		// An operation with a lease validation context for the
		// wrong incarnation fails without terminating the
		// stream, so that it can be retried over it.
		tt := newTestTag(t, 3)
		wrongLeaseValidationContext := object_pb.LeaseValidationContext_builder{
			ExpectedIncarnation: []byte("other incarnation"),
		}.Build()
		gomock.InOrder(
			leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(wrongLeaseValidationContext, nil),
			leaseValidationContextSource.EXPECT().ReportIncarnationMismatch(wrongLeaseValidationContext),
			leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil),
		)
		require.NoError(t, updater.UpdateTag(ctx, testNamespace, tt.key, tt.signedValue.ToUnvalidated(), []byte("lease")))
	})

	t.Run("Success", func(t *testing.T) {
		tt := newTestTag(t, 2)
		leaseValidationContextSource.EXPECT().GetLeaseValidationContext(gomock.Any()).Return(leaseValidationContext, nil)
		require.NoError(t, updater.UpdateTag(ctx, testNamespace, tt.key, tt.signedValue.ToUnvalidated(), []byte("lease")))
		backend.lock.Lock()
		defer backend.lock.Unlock()
		require.Equal(t, []byte("lease"), backend.updates[tt.key])
	})
}

func TestResolveTagsStreamFailure(t *testing.T) {
	// If the stream fails while an operation is in progress, the
	// operation should fail, and the next operation should create
	// a new stream.
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	backend := NewMockResolver(ctrl)
	var currentListener atomic.Pointer[bufconn.Listener]
	startServer := func() *grpc.Server {
		listener := bufconn.Listen(1 << 20)
		server := grpc.NewServer()
		tag_pb.RegisterResolverServer(server, tag.NewStorageFrontendResolverServer(backend, semaphore.NewWeighted(10)))
		go server.Serve(listener)
		currentListener.Store(listener)
		return server
	}
	server := startServer()
	client := tag_grpc.NewResolver(tag_pb.NewResolverClient(newTestClient(t, &currentListener)))

	tt := newTestTag(t, 1)
	started := make(chan struct{})
	backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).DoAndReturn(
		func(ctx context.Context, namespace object.Namespace, key tag.Key, minimumTimestamp *time.Time) (tag.UnvalidatedSignedValue, bool, error) {
			close(started)
			<-ctx.Done()
			return tag.UnvalidatedSignedValue{}, false, util.StatusFromContext(ctx)
		},
	)
	resolveErr := make(chan error, 1)
	go func() {
		_, _, err := client.ResolveTag(ctx, testNamespace, tt.key, nil)
		resolveErr <- err
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("Operation was not received by the server")
	}
	server.Stop()
	select {
	case err := <-resolveErr:
		require.Equal(t, codes.Unavailable, status.Code(err))
	case <-time.After(10 * time.Second):
		t.Fatal("Operation did not fail when the stream failed")
	}

	// The connection may still be reconnecting, in which case
	// creating a stream fails. A later call should succeed.
	server = startServer()
	defer server.Stop()
	backend.EXPECT().ResolveTag(gomock.Any(), testNamespace, tt.key, nil).Return(tt.signedValue.ToUnvalidated(), true, nil)
	require.Eventually(t, func() bool {
		_, complete, err := client.ResolveTag(ctx, testNamespace, tt.key, nil)
		return err == nil && complete
	}, time.Minute, 10*time.Millisecond)
}
