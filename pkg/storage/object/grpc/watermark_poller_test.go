package grpc_test

import (
	"context"
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/grpc"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"

	google_grpc "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"go.uber.org/mock/gomock"
)

// fakeNow provides a clock.Clock.Now() implementation whose value can
// be adjusted by tests.
type fakeNow struct {
	lock sync.Mutex
	now  time.Time
}

func (n *fakeNow) set(t time.Time) {
	n.lock.Lock()
	n.now = t
	n.lock.Unlock()
}

func (n *fakeNow) get() time.Time {
	n.lock.Lock()
	defer n.lock.Unlock()
	return n.now
}

// getIncarnationsHash computes the expected incarnations hash of a
// cluster consisting of shards "a" (weight 1) and "b" (weight 2).
func getIncarnationsHash(t *testing.T, incarnationA, incarnationB string) []byte {
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(object_pb.IncarnationsHashInput_builder{
		Shards: []*object_pb.IncarnationsHashInput_Shard{
			object_pb.IncarnationsHashInput_Shard_builder{Name: "a", Weight: 1, Incarnation: []byte(incarnationA)}.Build(),
			object_pb.IncarnationsHashInput_Shard_builder{Name: "b", Weight: 2, Incarnation: []byte(incarnationB)}.Build(),
		},
	}.Build())
	require.NoError(t, err)
	hash := sha256.Sum256(data)
	return hash[:]
}

func TestWatermarkPoller(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	// Shards are provided in an order that differs from their
	// names, to ensure the incarnations hash is computed in the
	// order of the names.
	clientB := NewMockUploaderClient(ctrl)
	clientA := NewMockUploaderClient(ctrl)
	clock := NewMockClock(ctrl)
	now := fakeNow{now: time.Unix(1000, 0)}
	clock.EXPECT().Now().DoAndReturn(now.get).AnyTimes()
	poller := grpc.NewWatermarkPoller(
		[]grpc.WatermarkPollerShard{
			{Name: "b", Weight: 2, Client: clientB},
			{Name: "a", Weight: 1, Client: clientA},
		},
		clock,
		10*time.Second,
		util.DefaultErrorLogger,
	)
	sourceB := poller.GetLeaseValidationContextSource(0)
	sourceA := poller.GetLeaseValidationContextSource(1)

	runCtx, cancel := context.WithCancel(ctx)
	runDone := make(chan struct{})
	go func() {
		poller.Run(runCtx)
		close(runDone)
	}()

	getAsync := func(source object.LeaseValidationContextSource) <-chan *object_pb.LeaseValidationContext {
		result := make(chan *object_pb.LeaseValidationContext, 1)
		go func() {
			leaseValidationContext, err := source.GetLeaseValidationContext(ctx)
			require.NoError(t, err)
			result <- leaseValidationContext
		}()
		return result
	}
	// Storage servers report the watermark and the time at which
	// it was obtained using their own clocks, which need not match
	// the clock of the storage frontend.
	getWatermarkResponse := func(watermark, obtainedAt int64, incarnation string) *object_pb.GetWatermarkResponse {
		return object_pb.GetWatermarkResponse_builder{
			Watermark: object_pb.Watermark_builder{
				Watermark:  &timestamppb.Timestamp{Seconds: watermark},
				ObtainedAt: &timestamppb.Timestamp{Seconds: obtainedAt},
			}.Build(),
			Incarnation: []byte(incarnation),
		}.Build()
	}
	expectGetWatermark := func(client *MockUploaderClient, watermark, obtainedAt int64, incarnation string, err error) {
		call := client.EXPECT().GetWatermark(gomock.Any(), testutil.EqProto(t, &emptypb.Empty{}))
		if err != nil {
			call.Return(nil, err)
		} else {
			call.Return(getWatermarkResponse(watermark, obtainedAt, incarnation), nil)
		}
	}
	// Announcements contain the lease validation context that
	// requests sent to the storage server will provide. Storage
	// servers return their watermark after invalidating leases.
	expectAnnounce := func(client *MockUploaderClient, expected *object_pb.LeaseValidationContext, watermark, obtainedAt int64, incarnation string, err error) {
		call := client.EXPECT().AnnounceIncarnationsHash(gomock.Any(), testutil.EqProto(t, expected))
		if err != nil {
			call.Return(nil, err)
		} else {
			call.Return(getWatermarkResponse(watermark, obtainedAt, incarnation), nil)
		}
	}
	expectTimer := func() (*MockTimer, chan time.Time, <-chan struct{}) {
		timer := NewMockTimer(ctrl)
		timerChannel := make(chan time.Time)
		timerCreated := make(chan struct{})
		clock.EXPECT().NewTimer(10 * time.Second).DoAndReturn(func(d time.Duration) (*MockTimer, <-chan time.Time) {
			close(timerCreated)
			return timer, timerChannel
		})
		return timer, timerChannel, timerCreated
	}
	leaseValidationContext := func(watermark, obtainedAt int64, incarnationsHash []byte, expectedIncarnation string) *object_pb.LeaseValidationContext {
		return object_pb.LeaseValidationContext_builder{
			Watermark: object_pb.Watermark_builder{
				Watermark:  &timestamppb.Timestamp{Seconds: watermark},
				ObtainedAt: &timestamppb.Timestamp{Seconds: obtainedAt},
			}.Build(),
			IncarnationsHash:    incarnationsHash,
			ExpectedIncarnation: []byte(expectedIncarnation),
		}.Build()
	}
	unavailable := status.Error(codes.Unavailable, "Server offline")
	hash1 := getIncarnationsHash(t, "a1", "b1")

	// No polling should take place until a request needs the
	// watermark. As no watermarks are known, the first request must
	// wait for polling to complete. The watermark of the replica
	// should use the highest watermark, and the time at which the
	// oldest of them was obtained.
	//
	// As the incarnations hash has not been announced, this
	// should be done before it is provided to requests. Storage
	// servers invalidate leases upon receiving it, which the
	// watermarks they return account for. These should be used
	// instead of the ones obtained through polling.
	expectGetWatermark(clientB, 900, 1000, "b1", nil)
	expectGetWatermark(clientA, 950, 1001, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(950, 1000, hash1, "b1"), 1000, 1002, "b1", nil)
	expectAnnounce(clientA, leaseValidationContext(950, 1000, hash1, "a1"), 1001, 1003, "a1", nil)
	_, timerChannel1, timerCreated1 := expectTimer()
	testutil.RequireEqualProto(t, leaseValidationContext(1001, 1002, hash1, "b1"), <-getAsync(sourceB))
	<-timerCreated1

	// While the watermarks are recent, requests should not wait.
	// As this marks the watermark as being used, another round of
	// polling should take place once the timer expires. The
	// expected incarnation depends on the storage server to which
	// the request is sent.
	now.set(time.Unix(1005, 0))
	leaseValidationContextA := <-getAsync(sourceA)
	testutil.RequireEqualProto(t, leaseValidationContext(1001, 1002, hash1, "a1"), leaseValidationContextA)

	// Until the watermarks are polled again, the same message
	// should be returned, so that callers can detect that requests
	// may share it.
	require.Same(t, leaseValidationContextA, <-getAsync(sourceA))

	// If the watermark of a storage server cannot be obtained,
	// the one obtained previously continues to be used. The time
	// at which the watermark of the replica was obtained should
	// reflect this.
	//
	// The incarnation of the storage server that could not be
	// reached may have changed as well. The incarnation that the
	// other storage server reports should therefore not be used,
	// as the resulting incarnations hash may be one that never
	// applied to the cluster.
	expectGetWatermark(clientB, 1010, 1010, "b2", nil)
	expectGetWatermark(clientA, 0, 0, "", unavailable)
	_, timerChannel2, timerCreated2 := expectTimer()
	now.set(time.Unix(1010, 0))
	timerChannel1 <- time.Unix(1010, 0)
	<-timerCreated2

	now.set(time.Unix(1015, 0))
	testutil.RequireEqualProto(t, leaseValidationContext(1010, 1003, hash1, "b1"), <-getAsync(sourceB))

	// Once the watermark becomes outdated, requests wait for the
	// next round of polling. Even if polling fails, they should
	// eventually be released, providing the outdated watermark.
	// Storage servers reject it if it's too old.
	expectGetWatermark(clientB, 0, 0, "", unavailable)
	expectGetWatermark(clientA, 0, 0, "", unavailable)
	_, timerChannel3, timerCreated3 := expectTimer()
	now.set(time.Unix(1020, 0))
	timerChannel2 <- time.Unix(1020, 0)
	<-timerCreated3

	now.set(time.Unix(1025, 0))
	result := getAsync(sourceB)
	expectGetWatermark(clientB, 1010, 1030, "b2", nil)
	expectGetWatermark(clientA, 0, 0, "", unavailable)
	_, timerChannel4, timerCreated4 := expectTimer()
	now.set(time.Unix(1030, 0))
	timerChannel3 <- time.Unix(1030, 0)
	testutil.RequireEqualProto(t, leaseValidationContext(1010, 1003, hash1, "b1"), <-result)
	<-timerCreated4

	// No requests were sent during the last interval. Polling
	// should stop once the timer expires.
	now.set(time.Unix(1040, 0))
	timerChannel4 <- time.Unix(1040, 0)

	// After a long period of inactivity, the next request must
	// wait for polling to resume and complete, as opposed to
	// returning the outdated watermark. The incarnation of one of
	// the storage servers changed in the meantime. Now that all
	// storage servers can be reached, this should cause the
	// incarnations hash to change and be announced.
	now.set(time.Unix(2000, 0))
	hash2 := getIncarnationsHash(t, "a1", "b2")
	releasePoll := make(chan struct{})
	clientB.EXPECT().GetWatermark(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *emptypb.Empty, ...any) (*object_pb.GetWatermarkResponse, error) {
			<-releasePoll
			return getWatermarkResponse(1500, 2000, "b2"), nil
		})
	expectGetWatermark(clientA, 1600, 2001, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(1600, 2000, hash2, "b2"), 1500, 2000, "b2", nil)
	expectAnnounce(clientA, leaseValidationContext(1600, 2000, hash2, "a1"), 1600, 2001, "a1", nil)
	timer5, _, timerCreated5 := expectTimer()
	result = getAsync(sourceB)
	select {
	case <-result:
		t.Fatal("Request should have waited for polling to complete")
	case <-time.After(100 * time.Millisecond):
	}
	close(releasePoll)
	testutil.RequireEqualProto(t, leaseValidationContext(1600, 2000, hash2, "b2"), <-result)
	<-timerCreated5

	// If a storage server rejects a request, polling should take
	// place immediately. Requests sent to that storage server should
	// wait for it to complete, while requests sent to other
	// storage servers may continue to use the information that is
	// currently known. The results obtained from storage servers
	// that already responded should not be used until polling
	// completes.
	timer5.EXPECT().Stop().Return(true)
	releasePoll = make(chan struct{})
	clientB.EXPECT().GetWatermark(gomock.Any(), gomock.Any()).
		DoAndReturn(func(context.Context, *emptypb.Empty, ...any) (*object_pb.GetWatermarkResponse, error) {
			<-releasePoll
			return getWatermarkResponse(1500, 2002, "b3"), nil
		})
	pollADone := make(chan struct{})
	clientA.EXPECT().GetWatermark(gomock.Any(), testutil.EqProto(t, &emptypb.Empty{})).
		DoAndReturn(func(context.Context, *emptypb.Empty, ...any) (*object_pb.GetWatermarkResponse, error) {
			defer close(pollADone)
			return getWatermarkResponse(1700, 2003, "a1"), nil
		})
	hash3 := getIncarnationsHash(t, "a1", "b3")
	expectAnnounce(clientB, leaseValidationContext(1700, 2002, hash3, "b3"), 1500, 2002, "b3", nil)
	expectAnnounce(clientA, leaseValidationContext(1700, 2002, hash3, "a1"), 1700, 2003, "a1", nil)
	timer6, _, timerCreated6 := expectTimer()
	now.set(time.Unix(2002, 0))
	sourceB.ReportIncarnationMismatch(leaseValidationContext(1600, 2000, hash2, "b2"))
	result = getAsync(sourceB)
	<-pollADone
	testutil.RequireEqualProto(t, leaseValidationContext(1600, 2000, hash2, "a1"), <-getAsync(sourceA))
	select {
	case <-result:
		t.Fatal("Request should have waited for polling to complete")
	case <-time.After(100 * time.Millisecond):
	}

	// Reporting a rejection by a storage server for which polling
	// is already taking place should not cause any additional
	// polling.
	sourceB.ReportIncarnationMismatch(leaseValidationContext(1600, 2000, hash2, "b2"))

	close(releasePoll)
	testutil.RequireEqualProto(t, leaseValidationContext(1700, 2002, hash3, "b3"), <-result)
	<-timerCreated6

	// Reports of rejections of requests that provided an
	// incarnation or incarnations hash that has been replaced
	// since should be ignored.
	sourceB.ReportIncarnationMismatch(leaseValidationContext(1600, 2000, hash2, "b2"))
	sourceA.ReportIncarnationMismatch(leaseValidationContext(1600, 2000, hash2, "a1"))
	testutil.RequireEqualProto(t, leaseValidationContext(1700, 2002, hash3, "b3"), <-getAsync(sourceB))

	// If a storage server rejects a request, even though polling
	// does not yield a different incarnations hash, another
	// storage frontend may have announced a different one. The
	// incarnations hash should be announced again. If that fails
	// for one of the storage servers, the results should still be
	// used, while the incarnations hash is announced once more
	// when polling takes place again.
	timer6.EXPECT().Stop().Return(true)
	expectGetWatermark(clientB, 1500, 2004, "b3", nil)
	expectGetWatermark(clientA, 1700, 2005, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(1700, 2004, hash3, "b3"), 2004, 2006, "b3", nil)
	expectAnnounce(clientA, leaseValidationContext(1700, 2004, hash3, "a1"), 0, 0, "", unavailable)
	_, timerChannel7, timerCreated7 := expectTimer()
	now.set(time.Unix(2004, 0))
	sourceA.ReportIncarnationMismatch(leaseValidationContext(1700, 2002, hash3, "a1"))
	testutil.RequireEqualProto(t, leaseValidationContext(2004, 2005, hash3, "a1"), <-getAsync(sourceA))
	<-timerCreated7
	testutil.RequireEqualProto(t, leaseValidationContext(2004, 2005, hash3, "b3"), <-getAsync(sourceB))

	expectGetWatermark(clientB, 2004, 2014, "b3", nil)
	expectGetWatermark(clientA, 1700, 2015, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(2004, 2014, hash3, "b3"), 2004, 2016, "b3", nil)
	expectAnnounce(clientA, leaseValidationContext(2004, 2014, hash3, "a1"), 2015, 2017, "a1", nil)
	_, timerChannel8, timerCreated8 := expectTimer()
	now.set(time.Unix(2014, 0))
	timerChannel7 <- time.Unix(2014, 0)
	<-timerCreated8
	testutil.RequireEqualProto(t, leaseValidationContext(2015, 2016, hash3, "b3"), <-getAsync(sourceB))

	// Once announcing has succeeded, it should not be done again
	// for as long as the incarnations hash remains the same.
	expectGetWatermark(clientB, 2004, 2024, "b3", nil)
	expectGetWatermark(clientA, 2015, 2025, "a1", nil)
	_, timerChannel9, timerCreated9 := expectTimer()
	now.set(time.Unix(2024, 0))
	timerChannel8 <- time.Unix(2024, 0)
	<-timerCreated9
	testutil.RequireEqualProto(t, leaseValidationContext(2015, 2024, hash3, "b3"), <-getAsync(sourceB))

	// If announcing a different incarnations hash fails for one
	// of the storage servers, it may not have invalidated leases.
	// The previous incarnations hash should continue to be used,
	// as the storage servers that did process the announcement
	// reject requests providing it. Requests that are rejected
	// while announcing is in progress should wait for it to
	// complete, without causing polling to take place again.
	hash4 := getIncarnationsHash(t, "a1", "b4")
	expectGetWatermark(clientB, 2004, 2034, "b4", nil)
	expectGetWatermark(clientA, 2015, 2035, "a1", nil)
	announcing := make(chan struct{})
	releaseAnnounce := make(chan struct{})
	clientB.EXPECT().AnnounceIncarnationsHash(gomock.Any(), testutil.EqProto(t, leaseValidationContext(2015, 2034, hash4, "b4"))).
		DoAndReturn(func(context.Context, *object_pb.LeaseValidationContext, ...any) (*object_pb.GetWatermarkResponse, error) {
			close(announcing)
			<-releaseAnnounce
			return getWatermarkResponse(2034, 2036, "b4"), nil
		})
	expectAnnounce(clientA, leaseValidationContext(2015, 2034, hash4, "a1"), 0, 0, "", unavailable)
	timer10, _, timerCreated10 := expectTimer()
	now.set(time.Unix(2034, 0))
	timerChannel9 <- time.Unix(2034, 0)
	<-announcing
	sourceB.ReportIncarnationMismatch(leaseValidationContext(2015, 2024, hash3, "b3"))
	result = getAsync(sourceB)
	select {
	case <-result:
		t.Fatal("Request should have waited for announcing to complete")
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseAnnounce)
	testutil.RequireEqualProto(t, leaseValidationContext(2034, 2035, hash3, "b3"), <-result)
	<-timerCreated10

	// The next time a request is rejected, the incarnations hash
	// should be announced again.
	timer10.EXPECT().Stop().Return(true)
	expectGetWatermark(clientB, 2034, 2040, "b4", nil)
	expectGetWatermark(clientA, 2015, 2041, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(2034, 2040, hash4, "b4"), 2034, 2042, "b4", nil)
	expectAnnounce(clientA, leaseValidationContext(2034, 2040, hash4, "a1"), 2041, 2043, "a1", nil)
	_, timerChannel11, timerCreated11 := expectTimer()
	now.set(time.Unix(2040, 0))
	sourceB.ReportIncarnationMismatch(leaseValidationContext(2034, 2035, hash3, "b3"))
	testutil.RequireEqualProto(t, leaseValidationContext(2041, 2042, hash4, "b4"), <-getAsync(sourceB))
	<-timerCreated11
	testutil.RequireEqualProto(t, leaseValidationContext(2041, 2042, hash4, "a1"), <-getAsync(sourceA))

	// If polling did not obtain the incarnations of all storage
	// servers, doing it again is unlikely to help. Requests that
	// are rejected should not cause polling to take place
	// immediately, as that would be done for every request for as
	// long as a storage server cannot be reached.
	expectGetWatermark(clientB, 2034, 2050, "b4", nil)
	expectGetWatermark(clientA, 0, 0, "", unavailable)
	_, timerChannel12, timerCreated12 := expectTimer()
	now.set(time.Unix(2050, 0))
	timerChannel11 <- time.Unix(2050, 0)
	<-timerCreated12
	sourceB.ReportIncarnationMismatch(leaseValidationContext(2041, 2043, hash4, "b4"))
	testutil.RequireEqualProto(t, leaseValidationContext(2041, 2043, hash4, "b4"), <-getAsync(sourceB))

	// Once the incarnations of all storage servers are obtained
	// again, the incarnations hash should be announced, as another
	// storage frontend may have announced a different one.
	expectGetWatermark(clientB, 2034, 2060, "b4", nil)
	expectGetWatermark(clientA, 2041, 2061, "a1", nil)
	expectAnnounce(clientB, leaseValidationContext(2041, 2060, hash4, "b4"), 2034, 2062, "b4", nil)
	expectAnnounce(clientA, leaseValidationContext(2041, 2060, hash4, "a1"), 2041, 2063, "a1", nil)
	timer13, _, timerCreated13 := expectTimer()
	now.set(time.Unix(2060, 0))
	timerChannel12 <- time.Unix(2060, 0)
	<-timerCreated13
	testutil.RequireEqualProto(t, leaseValidationContext(2041, 2062, hash4, "b4"), <-getAsync(sourceB))

	// Requests that wait for polling to complete should respect
	// cancellation of their context.
	now.set(time.Unix(3000, 0))
	canceledCtx, cancelRequest := context.WithCancel(ctx)
	cancelRequest()
	_, err := sourceA.GetLeaseValidationContext(canceledCtx)
	testutil.RequireEqualStatus(t, status.Error(codes.Canceled, "context canceled"), err)

	// Stopping the poller should not cause any further polling.
	timer13.EXPECT().Stop().Return(true)
	cancel()
	<-runDone
}

func TestWatermarkPollerNeverObtained(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	client := NewMockUploaderClient(ctrl)
	clock := NewMockClock(ctrl)
	clock.EXPECT().Now().Return(time.Unix(1000, 0)).AnyTimes()
	poller := grpc.NewWatermarkPoller(
		[]grpc.WatermarkPollerShard{
			{Name: "a", Weight: 1, Client: client},
		},
		clock,
		10*time.Second,
		util.DefaultErrorLogger,
	)

	runCtx, cancel := context.WithCancel(ctx)
	runDone := make(chan struct{})
	go func() {
		poller.Run(runCtx)
		close(runDone)
	}()

	// If the incarnation of a storage server has never been
	// obtained, no lease validation context can be provided.
	timer := NewMockTimer(ctrl)
	client.EXPECT().GetWatermark(gomock.Any(), gomock.Any()).
		Return(nil, status.Error(codes.Unavailable, "Server offline"))
	clock.EXPECT().NewTimer(10*time.Second).Return(timer, make(chan time.Time))
	_, err := poller.GetLeaseValidationContextSource(0).GetLeaseValidationContext(ctx)
	testutil.RequireEqualStatus(t, status.Error(codes.Unavailable, "Incarnations of one or more storage servers have not been obtained yet"), err)

	timer.EXPECT().Stop().Return(true)
	cancel()
	<-runDone
}

// fakeShard is a storage server whose leases are invalidated by raising
// its own watermark to the current time, like storage shards do.
type fakeShard struct {
	now *fakeNow

	lock           sync.Mutex
	watermark      *object.Watermark
	server         object_pb.UploaderServer
	ownWatermark   time.Time
	invalidations  int
	incarnationSeq int
}

func newFakeShard(now *fakeNow) *fakeShard {
	s := &fakeShard{now: now}
	s.restart()
	return s
}

// restart the storage server uncleanly, causing it to lose its data
// and to get a new incarnation.
func (s *fakeShard) restart() {
	s.lock.Lock()
	defer s.lock.Unlock()
	s.incarnationSeq++
	s.ownWatermark = s.now.get()
	s.watermark = object.NewWatermark(
		fakeNowClock{now: s.now},
		time.Minute,
		[]byte{byte(s.incarnationSeq)},
		/* lastIncarnationsHash = */ nil,
		func() {
			s.lock.Lock()
			s.ownWatermark = s.now.get()
			s.invalidations++
			s.lock.Unlock()
		},
	)
	s.server = object.NewUploaderServer(
		/* uploader = */ nil,
		s.watermark,
		func() (time.Time, time.Time) {
			s.lock.Lock()
			defer s.lock.Unlock()
			return s.ownWatermark, s.now.get()
		},
		/* objectStoreSemaphore = */ nil,
	)
}

func (s *fakeShard) get() (*object.Watermark, object_pb.UploaderServer) {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.watermark, s.server
}

func (s *fakeShard) getInvalidations() int {
	s.lock.Lock()
	defer s.lock.Unlock()
	return s.invalidations
}

// processRequest lets the storage server process the lease validation
// context of a request. Upon success, it returns the watermark against
// which the storage server checks leases as part of the request.
func (s *fakeShard) processRequest(leaseValidationContext *object_pb.LeaseValidationContext) (time.Time, error) {
	watermark, _ := s.get()
	if err := watermark.ProcessLeaseValidationContext(leaseValidationContext); err != nil {
		return time.Time{}, err
	}
	s.lock.Lock()
	defer s.lock.Unlock()
	if clusterWatermark := watermark.Get(); clusterWatermark.After(s.ownWatermark) {
		return clusterWatermark, nil
	}
	return s.ownWatermark, nil
}

// fakeNowClock is a clock.Clock that only provides the current time.
type fakeNowClock struct {
	clock.Clock
	now *fakeNow
}

func (c fakeNowClock) Now() time.Time {
	return c.now.get()
}

// fakeShardClient is the connection of a single storage frontend to a
// fakeShard.
type fakeShardClient struct {
	object_pb.UploaderClient
	shard       *fakeShard
	unreachable atomic.Bool
}

func (c *fakeShardClient) GetWatermark(ctx context.Context, request *emptypb.Empty, opts ...google_grpc.CallOption) (*object_pb.GetWatermarkResponse, error) {
	if c.unreachable.Load() {
		return nil, status.Error(codes.Unavailable, "Server offline")
	}
	_, server := c.shard.get()
	return server.GetWatermark(ctx, request)
}

func (c *fakeShardClient) AnnounceIncarnationsHash(ctx context.Context, request *object_pb.LeaseValidationContext, opts ...google_grpc.CallOption) (*object_pb.GetWatermarkResponse, error) {
	if c.unreachable.Load() {
		return nil, status.Error(codes.Unavailable, "Server offline")
	}
	_, server := c.shard.get()
	return server.AnnounceIncarnationsHash(ctx, request)
}

// fakeFrontend is a storage frontend that sends requests to a cluster
// of two fakeShards.
type fakeFrontend struct {
	clients [2]*fakeShardClient
	sources [2]object.LeaseValidationContextSource
	// The channel of the timer that the poller uses to wait for
	// its interval to elapse.
	timerChannel chan time.Time
	// Closed once the poller has stopped running.
	stopped chan struct{}
}

// newFakeFrontend creates a storage frontend whose poller only polls
// when requests need it to, or when waitForInterval() is called. The
// poller runs until the context is canceled.
func newFakeFrontend(ctx context.Context, ctrl *gomock.Controller, now *fakeNow, shards [2]*fakeShard) *fakeFrontend {
	mockClock := NewMockClock(ctrl)
	mockClock.EXPECT().Now().DoAndReturn(now.get).AnyTimes()
	timer := NewMockTimer(ctrl)
	timer.EXPECT().Stop().Return(true).AnyTimes()
	f := &fakeFrontend{
		timerChannel: make(chan time.Time),
		stopped:      make(chan struct{}),
	}
	mockClock.EXPECT().NewTimer(time.Hour).Return(timer, f.timerChannel).AnyTimes()
	pollerShards := make([]grpc.WatermarkPollerShard, 0, len(shards))
	for i, shard := range shards {
		f.clients[i] = &fakeShardClient{shard: shard}
		pollerShards = append(pollerShards, grpc.WatermarkPollerShard{
			Name:   string(rune('a' + i)),
			Weight: 1,
			Client: f.clients[i],
		})
	}
	poller := grpc.NewWatermarkPoller(pollerShards, mockClock, time.Hour, util.DefaultErrorLogger)
	for i := range shards {
		f.sources[i] = poller.GetLeaseValidationContextSource(i)
	}
	go func() {
		poller.Run(ctx)
		close(f.stopped)
	}()
	return f
}

// waitForInterval lets the interval of the poller elapse, and waits for
// the polling that this causes to complete. The interval only elapses
// again once polling has completed.
func (f *fakeFrontend) waitForInterval(now time.Time) {
	f.timerChannel <- now
	f.timerChannel <- now
}

// sendRequest sends a request to a storage server, in the same way
// clients of storage servers do. Upon success, it returns the watermark
// against which the storage server checks leases as part of the
// request.
func (f *fakeFrontend) sendRequest(ctx context.Context, shardIndex int) (time.Time, error) {
	return object.CallWithLeaseValidationContext(ctx, f.sources[shardIndex], f.clients[shardIndex].shard.processRequest)
}

func TestWatermarkPollerIncarnationChange(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)
	ctx, cancel := context.WithCancel(ctx)

	// Create a cluster of two storage servers that is accessed by
	// two storage frontends. The first storage frontend to send a
	// request announces the incarnations hash, causing leases to
	// be invalidated. The other storage frontend announces the
	// same incarnations hash, which has no effect.
	now := &fakeNow{now: time.Unix(1000, 0)}
	shards := [...]*fakeShard{newFakeShard(now), newFakeShard(now)}
	frontend1 := newFakeFrontend(ctx, ctrl, now, shards)
	frontend2 := newFakeFrontend(ctx, ctrl, now, shards)
	defer func() {
		cancel()
		<-frontend1.stopped
		<-frontend2.stopped
	}()
	requireInvalidations := func(expected int) {
		t.Helper()
		for _, shard := range shards {
			require.Equal(t, expected, shard.getInvalidations())
		}
	}
	for _, frontend := range []*fakeFrontend{frontend1, frontend2} {
		for shardIndex := range shards {
			_, err := frontend.sendRequest(ctx, shardIndex)
			require.NoError(t, err)
		}
	}
	requireInvalidations(1)

	// Restart one of the storage servers. The storage frontend
	// that sends a request to it obtains its new incarnation, and
	// announces the resulting incarnations hash to all storage
	// servers before retrying the request.
	now.set(time.Unix(1010, 0))
	shards[1].restart()
	now.set(time.Unix(1020, 0))
	_, err := frontend1.sendRequest(ctx, 1)
	require.NoError(t, err)
	requireInvalidations(2)

	// A lease that the storage server holding a child hands out
	// from now on should be accepted by the storage server holding
	// its parent. This requires that both of them have invalidated
	// leases before either of them receives a request providing
	// the new incarnations hash.
	now.set(time.Unix(1021, 0))
	childWatermark, err := frontend1.sendRequest(ctx, 1)
	require.NoError(t, err)
	childLease := now.get()
	require.False(t, childLease.Before(childWatermark))
	now.set(time.Unix(1022, 0))
	parentWatermark, err := frontend1.sendRequest(ctx, 0)
	require.NoError(t, err)
	require.False(t, childLease.Before(parentWatermark), "Lease %s of the child is below watermark %s of the storage server holding the parent", childLease, parentWatermark)

	// The other storage frontend has not observed the new
	// incarnation, and is unable to obtain it. Its requests should
	// be rejected, as opposed to causing leases to be invalidated.
	// It should also not announce the incarnations hash it used
	// so far.
	frontend2.clients[1].unreachable.Store(true)
	for i := 0; i < 5; i++ {
		_, err := frontend2.sendRequest(ctx, 0)
		testutil.RequirePrefixedStatus(t, status.Error(codes.Unavailable, "Storage server kept rejecting the lease validation context: Request provided incarnations hash "), err)
		_, err = frontend1.sendRequest(ctx, 0)
		require.NoError(t, err)
	}
	requireInvalidations(2)

	// Once it can obtain the new incarnation, which it attempts at
	// its regular interval, it should use the same incarnations
	// hash as the other storage frontend. Requests of both should
	// be processed, without leases being invalidated once more.
	frontend2.clients[1].unreachable.Store(false)
	frontend2.waitForInterval(now.get())
	for i := 0; i < 5; i++ {
		for _, frontend := range []*fakeFrontend{frontend2, frontend1} {
			for shardIndex := range shards {
				_, err := frontend.sendRequest(ctx, shardIndex)
				require.NoError(t, err)
			}
		}
	}
	requireInvalidations(2)
}
