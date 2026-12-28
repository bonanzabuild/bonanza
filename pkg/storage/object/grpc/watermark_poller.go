package grpc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"
	"sort"
	"sync"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// WatermarkPollerShard contains the properties of a single storage
// server whose watermark is polled by WatermarkPoller.
type WatermarkPollerShard struct {
	// The name and weight of the storage server, as used to
	// partition the key space. These are included in the
	// incarnations hash, so that changes to the layout of the key
	// space cause leases to be invalidated.
	Name   string
	Weight uint32

	Client object_pb.UploaderClient
}

// WatermarkPoller obtains the watermarks and incarnations of all
// storage servers in a replica. Storage frontends attach the resulting
// lease validation context to requests that need to check leases, so
// that storage servers can check leases against the highest watermark
// of the replica, as opposed to just their own.
//
// The watermark of the replica also carries the time at which the
// oldest of the watermarks of the storage servers was obtained, so that
// storage servers can reject requests if the watermark of one of the
// storage servers could not be obtained for an extended period of time.
// All of these timestamps are computed by storage servers. The clock of
// the storage frontend is only used to determine when to poll.
//
// Watermarks are only polled while requests that need them are being
// sent. This prevents the poller from generating any traffic while the
// cluster is idle. As the watermark may have changed significantly
// while polling was suspended (e.g., due to a storage server restarting
// uncleanly), requests never use watermarks that were requested more
// than twice the polling interval ago. They wait for the watermarks to
// be polled again instead.
//
// If a storage server reports that a request was intended for another
// incarnation, or that it provided an incarnations hash that differs
// from the one that was announced last, the watermarks are polled again
// immediately. Requests sent to that storage server wait for this to
// complete.
//
// The results of polling are only published once polling of all
// storage servers completes, so that requests never combine the
// results of a poll that is in progress with the ones of a previous
// poll.
//
// Storage servers invalidate leases by raising their own watermark
// when a different incarnations hash is announced to them. Whenever
// polling yields a different incarnations hash, it is therefore
// announced to all storage servers before the results are published,
// together with the watermarks that the storage servers return. This
// ensures that the watermark of the cluster that requests provide along
// with a new incarnations hash accounts for the leases that were
// invalidated because of it. Without it, storage servers would hand
// out leases that other storage servers already consider invalid.
//
// Incarnations are only used if polling obtained the ones of all
// storage servers. If a storage server cannot be reached, its
// incarnation may have changed, while another storage frontend may
// already have announced an incarnations hash that accounts for it.
// Announcing an incarnations hash that is based on the incarnation
// obtained previously would cause leases to be invalidated on behalf of
// an outdated view of the cluster, and once more when the other storage
// frontend announces its incarnations hash again. The incarnations
// obtained previously therefore continue to be used. Storage servers
// reject such requests if another incarnations hash was announced to
// them in the meantime. As polling again is unlikely to help, such
// rejections don't cause polling to take place immediately.
//
// The same holds if announcing fails for one or more storage servers,
// as they may not have invalidated leases.
type WatermarkPoller struct {
	shards             []WatermarkPollerShard
	shardIndicesByName []int
	clock              clock.Clock
	interval           time.Duration
	errorLogger        util.ErrorLogger

	wakeup chan struct{}

	lock sync.Mutex
	// The latest state obtained from each storage server.
	states []shardState
	// Hash of the names, weights and incarnations of all storage
	// servers contained in states. Nil if the incarnations of all
	// storage servers have not been obtained yet.
	incarnationsHash []byte
	// Whether the incarnations hash needs to be announced to all
	// storage servers, even if polling does not yield a different
	// value. This is the case if announcing it failed, or if a
	// storage server rejected a request, as another storage
	// frontend may have announced a different incarnations hash.
	announce bool
	// Whether the poll in progress is announcing an incarnations
	// hash. Storage servers that have processed the announcement
	// reject requests providing the previous incarnations hash.
	announcing bool
	// Whether the last poll failed to obtain the incarnations of
	// one or more storage servers.
	partial bool
	// The watermark of the cluster, computed from states. Nil if
	// the incarnations of all storage servers have not been
	// obtained yet.
	clusterWatermark *object_pb.Watermark
	// The time at which the oldest of the watermarks in states was
	// requested.
	oldestRequestedAt time.Time
	// Cached lease validation contexts for each storage server.
	// Elements are nil if they need to be recomputed. Returning
	// the same message until the states change allows callers to
	// detect that requests can share a lease validation context.
	leaseValidationContexts []*object_pb.LeaseValidationContext
	// Whether polling is suspended due to inactivity, meaning
	// that the next request needs to wake up Run().
	suspended bool
	// Whether the watermark was requested since polling was last
	// performed.
	used bool
	// The number of polls that have started and completed.
	pollsStarted   uint64
	pollsCompleted uint64
	// Closed once the next poll completes.
	nextPollCompleted chan struct{}
}

// shardState contains the latest watermark and incarnation that were
// obtained from a single storage server.
type shardState struct {
	// The time at which the watermark was requested. Zero if no
	// watermark has been obtained yet.
	requestedAt time.Time
	// The watermark reported by the storage server, or nil if the
	// storage server has not lost any data yet.
	watermark *timestamppb.Timestamp
	// The time at which the watermark was obtained, according to
	// the clock of the storage server.
	obtainedAt *timestamppb.Timestamp
	// The incarnation of the storage server, as of the last time
	// the incarnations of all storage servers were obtained.
	incarnation []byte
	// If non-zero, the storage server rejected a request, because
	// its incarnation differs from the one above, or because the
	// incarnations hash differs from the one that was announced to
	// it last. Requests sent to the storage server need to wait for
	// the poll with this number to complete.
	refreshByPoll uint64
}

// NewWatermarkPoller creates a WatermarkPoller that polls the
// watermarks of the provided storage servers. Run() needs to be called
// to perform the actual polling.
func NewWatermarkPoller(shards []WatermarkPollerShard, clock clock.Clock, interval time.Duration, errorLogger util.ErrorLogger) *WatermarkPoller {
	shardIndicesByName := make([]int, len(shards))
	for i := range shardIndicesByName {
		shardIndicesByName[i] = i
	}
	sort.Slice(shardIndicesByName, func(i, j int) bool {
		return shards[shardIndicesByName[i]].Name < shards[shardIndicesByName[j]].Name
	})
	return &WatermarkPoller{
		shards:             shards,
		shardIndicesByName: shardIndicesByName,
		clock:              clock,
		interval:           interval,
		errorLogger:        errorLogger,

		wakeup:                  make(chan struct{}, 1),
		states:                  make([]shardState, len(shards)),
		leaseValidationContexts: make([]*object_pb.LeaseValidationContext, len(shards)),
		suspended:               true,
		nextPollCompleted:       make(chan struct{}),
	}
}

// wakeupLocked causes Run() to poll immediately, regardless of whether
// it is suspended or waiting for the polling interval to elapse.
func (p *WatermarkPoller) wakeupLocked() {
	p.suspended = false
	select {
	case p.wakeup <- struct{}{}:
	default:
	}
}

// computeIncarnationsHash returns the hash of the names, weights and
// incarnations of all storage servers, given their states.
func (p *WatermarkPoller) computeIncarnationsHash(states []shardState) []byte {
	shards := make([]*object_pb.IncarnationsHashInput_Shard, 0, len(p.shards))
	for _, i := range p.shardIndicesByName {
		shards = append(shards, object_pb.IncarnationsHashInput_Shard_builder{
			Name:        p.shards[i].Name,
			Weight:      p.shards[i].Weight,
			Incarnation: states[i].incarnation,
		}.Build())
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(object_pb.IncarnationsHashInput_builder{
		Shards: shards,
	}.Build())
	if err != nil {
		panic(err)
	}
	hash := sha256.Sum256(data)
	return hash[:]
}

// getClusterWatermark computes the watermark of the cluster, given the
// states of all storage servers. It also returns the time at which the
// oldest of the watermarks was requested. It returns false if the
// watermarks of one or more storage servers have not been obtained yet.
func getClusterWatermark(states []shardState) (*object_pb.Watermark, time.Time, bool) {
	var oldestRequestedAt time.Time
	var highestWatermark, oldestObtainedAt *timestamppb.Timestamp
	for _, state := range states {
		if state.requestedAt.IsZero() {
			return nil, time.Time{}, false
		}
		if oldestRequestedAt.IsZero() || state.requestedAt.Before(oldestRequestedAt) {
			oldestRequestedAt = state.requestedAt
		}
		if state.watermark != nil && (highestWatermark == nil || state.watermark.AsTime().After(highestWatermark.AsTime())) {
			highestWatermark = state.watermark
		}
		if oldestObtainedAt == nil || state.obtainedAt.AsTime().Before(oldestObtainedAt.AsTime()) {
			oldestObtainedAt = state.obtainedAt
		}
	}
	return object_pb.Watermark_builder{
		Watermark:  highestWatermark,
		ObtainedAt: oldestObtainedAt,
	}.Build(), oldestRequestedAt, true
}

// getLeaseValidationContextLocked computes the lease validation context
// for requests sent to a given storage server. It returns false if the
// watermarks or the incarnations of the storage servers need to be
// polled before it can be used.
func (p *WatermarkPoller) getLeaseValidationContextLocked(shardIndex int, now time.Time) (*object_pb.LeaseValidationContext, bool) {
	if p.clusterWatermark == nil {
		return nil, false
	}
	leaseValidationContext := p.leaseValidationContexts[shardIndex]
	if leaseValidationContext == nil {
		leaseValidationContext = object_pb.LeaseValidationContext_builder{
			Watermark:           p.clusterWatermark,
			IncarnationsHash:    p.incarnationsHash,
			ExpectedIncarnation: p.states[shardIndex].incarnation,
		}.Build()
		p.leaseValidationContexts[shardIndex] = leaseValidationContext
	}
	return leaseValidationContext, !now.After(p.oldestRequestedAt.Add(2*p.interval)) && p.states[shardIndex].refreshByPoll == 0
}

// getLeaseValidationContext returns the lease validation context for
// requests sent to a given storage server. It causes polling to resume
// if it was suspended due to inactivity. If the information that is
// known is outdated, it waits for it to be polled again.
func (p *WatermarkPoller) getLeaseValidationContext(ctx context.Context, shardIndex int) (*object_pb.LeaseValidationContext, error) {
	p.lock.Lock()
	p.used = true
	if p.suspended {
		p.wakeupLocked()
	}
	if leaseValidationContext, ok := p.getLeaseValidationContextLocked(shardIndex, p.clock.Now()); ok {
		p.lock.Unlock()
		return leaseValidationContext, nil
	}

	// Wait for the next poll to complete. If the incarnation of
	// the storage server needs to be refreshed, wait for a poll
	// that started after this was reported.
	waitForPoll := p.pollsCompleted + 1
	if refreshByPoll := p.states[shardIndex].refreshByPoll; waitForPoll < refreshByPoll {
		waitForPoll = refreshByPoll
	}
	for p.pollsCompleted < waitForPoll {
		nextPollCompleted := p.nextPollCompleted
		p.lock.Unlock()
		select {
		case <-nextPollCompleted:
		case <-ctx.Done():
			return nil, util.StatusFromContext(ctx)
		}
		p.lock.Lock()
	}

	// If polling failed, provide the outdated information anyway.
	// Storage servers reject it if it's too old.
	defer p.lock.Unlock()
	leaseValidationContext, _ := p.getLeaseValidationContextLocked(shardIndex, p.clock.Now())
	if leaseValidationContext == nil {
		return nil, status.Error(codes.Unavailable, "Incarnations of one or more storage servers have not been obtained yet")
	}
	return leaseValidationContext, nil
}

// reportIncarnationMismatch is called when a storage server rejected a
// request, because it was intended for another incarnation, or because
// it provided an incarnations hash that differs from the one that was
// announced to the storage server last. It causes the incarnations of
// the storage servers to be polled again. As another storage frontend
// may have announced a different incarnations hash, the resulting
// incarnations hash is announced as well.
func (p *WatermarkPoller) reportIncarnationMismatch(shardIndex int, leaseValidationContext *object_pb.LeaseValidationContext) {
	p.lock.Lock()
	defer p.lock.Unlock()
	state := &p.states[shardIndex]
	if state.refreshByPoll != 0 ||
		!bytes.Equal(state.incarnation, leaseValidationContext.GetExpectedIncarnation()) ||
		!bytes.Equal(p.incarnationsHash, leaseValidationContext.GetIncarnationsHash()) {
		// Polling is already going to take place, or its
		// results were published since the request was sent.
		return
	}
	if p.announcing {
		// The storage server likely rejected the request
		// because it already processed the announcement in
		// progress. Let the request wait for it to complete.
		state.refreshByPoll = p.pollsStarted
		return
	}
	p.announce = true
	if p.partial {
		// Polling again is unlikely to obtain the incarnations
		// of all storage servers. Let requests fail until
		// polling does at its regular interval, as opposed to
		// polling for every request that is rejected.
		return
	}
	state.refreshByPoll = p.pollsStarted + 1
	p.wakeupLocked()
}

// GetLeaseValidationContextSource returns a LeaseValidationContextSource
// that can be used to obtain lease validation contexts for requests
// sent to a given storage server.
func (p *WatermarkPoller) GetLeaseValidationContextSource(shardIndex int) object.LeaseValidationContextSource {
	return &watermarkPollerShardSource{
		poller:     p,
		shardIndex: shardIndex,
	}
}

// callShards calls a method that returns the watermark of a storage
// server against all storage servers in parallel. For each of the calls
// that succeeds, the watermark contained in states is replaced, and the
// response is returned.
func (p *WatermarkPoller) callShards(ctx context.Context, states []shardState, call func(shardIndex int) (*object_pb.GetWatermarkResponse, error), errorFormat string) []*object_pb.GetWatermarkResponse {
	responses := make([]*object_pb.GetWatermarkResponse, len(p.shards))
	var wg sync.WaitGroup
	for i, shard := range p.shards {
		wg.Add(1)
		go func() {
			defer wg.Done()
			requestedAt := p.clock.Now()
			response, err := call(i)
			var watermark *object_pb.Watermark
			var watermarkTime *timestamppb.Timestamp
			if err == nil {
				watermark = response.GetWatermark()
				err = watermark.GetObtainedAt().CheckValid()
				watermarkTime = watermark.GetWatermark()
				if err == nil && watermarkTime != nil {
					err = watermarkTime.CheckValid()
				}
			}
			if err != nil {
				if ctx.Err() == nil {
					p.errorLogger.Log(util.StatusWrapf(err, errorFormat, shard.Name))
				}
				return
			}
			state := &states[i]
			state.requestedAt = requestedAt
			state.watermark = watermarkTime
			state.obtainedAt = watermark.GetObtainedAt()
			responses[i] = response
		}()
	}
	wg.Wait()
	return responses
}

// pollOnce obtains the watermarks and incarnations of all storage
// servers, and publishes them once all calls complete. If this yields
// an incarnations hash that needs to be announced, this is done before
// the results are published.
func (p *WatermarkPoller) pollOnce(ctx context.Context) {
	p.lock.Lock()
	p.pollsStarted++
	states := append([]shardState(nil), p.states...)
	incarnationsHash := p.incarnationsHash
	announce := p.announce
	p.announce = false
	p.lock.Unlock()

	// If the watermark of a storage server cannot be obtained, the
	// one obtained previously continues to be used.
	responses := p.callShards(
		ctx,
		states,
		func(shardIndex int) (*object_pb.GetWatermarkResponse, error) {
			return p.shards[shardIndex].Client.GetWatermark(ctx, &emptypb.Empty{})
		},
		"Failed to obtain watermark of shard %#v",
	)

	// Only use the incarnations if the ones of all storage servers
	// were obtained, and announcing the resulting incarnations hash
	// succeeded for all of them. A storage server for which
	// announcing failed may not have invalidated leases, while
	// requests providing the previous incarnations hash would
	// still be processed by it.
	partial := slices.Contains(responses, nil)
	if !partial {
		newStates := slices.Clone(states)
		for i, response := range responses {
			newStates[i].incarnation = response.GetIncarnation()
		}
		newIncarnationsHash := p.computeIncarnationsHash(newStates)
		if announce || !bytes.Equal(newIncarnationsHash, incarnationsHash) {
			p.lock.Lock()
			p.announcing = true
			p.lock.Unlock()

			// Storage servers return their watermark
			// after invalidating leases, which needs to
			// be used from now on.
			clusterWatermark, _, _ := getClusterWatermark(states)
			announceResponses := p.callShards(
				ctx,
				states,
				func(shardIndex int) (*object_pb.GetWatermarkResponse, error) {
					return p.shards[shardIndex].Client.AnnounceIncarnationsHash(ctx, object_pb.LeaseValidationContext_builder{
						Watermark:           clusterWatermark,
						IncarnationsHash:    newIncarnationsHash,
						ExpectedIncarnation: newStates[shardIndex].incarnation,
					}.Build())
				},
				"Failed to announce incarnations hash to shard %#v",
			)
			announce = slices.Contains(announceResponses, nil)
			if !announce {
				for i := range states {
					states[i].incarnation = newStates[i].incarnation
				}
				incarnationsHash = newIncarnationsHash
			}
		}
	}

	// Publish the results, and unblock requests that are waiting
	// for the watermarks to be polled. This is also done if polling
	// or announcing failed, as requests are likely to fail in that
	// case as well.
	p.lock.Lock()
	for i, state := range states {
		published := &p.states[i]
		published.requestedAt = state.requestedAt
		published.watermark = state.watermark
		published.obtainedAt = state.obtainedAt
		published.incarnation = state.incarnation
	}
	p.incarnationsHash = incarnationsHash
	if announce {
		p.announce = true
	}
	p.announcing = false
	p.partial = partial
	if incarnationsHash != nil {
		p.clusterWatermark, p.oldestRequestedAt, _ = getClusterWatermark(p.states)
	}
	clear(p.leaseValidationContexts)
	p.pollsCompleted++
	for i := range p.states {
		if state := &p.states[i]; state.refreshByPoll != 0 && state.refreshByPoll <= p.pollsCompleted {
			state.refreshByPoll = 0
		}
	}
	close(p.nextPollCompleted)
	p.nextPollCompleted = make(chan struct{})
	p.lock.Unlock()
}

// Run polls the watermarks of the storage servers for as long as
// requests are sent that need them. It returns when the context is
// cancelled.
func (p *WatermarkPoller) Run(ctx context.Context) {
	for {
		// Wait for a request to need the watermark.
		select {
		case <-ctx.Done():
			return
		case <-p.wakeup:
		}

		// Poll until an entire interval passes without any
		// requests needing the watermark.
		for {
			p.lock.Lock()
			p.used = false
			p.lock.Unlock()

			p.pollOnce(ctx)

			// Wait for the interval to elapse. Poll
			// immediately if a storage server rejected a
			// request.
			timer, t := p.clock.NewTimer(p.interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-p.wakeup:
				timer.Stop()
				continue
			case <-t:
			}

			p.lock.Lock()
			if !p.used {
				p.suspended = true
				p.lock.Unlock()
				break
			}
			p.lock.Unlock()
		}
	}
}

// watermarkPollerShardSource is the LeaseValidationContextSource that
// is returned by WatermarkPoller.GetLeaseValidationContextSource().
type watermarkPollerShardSource struct {
	poller     *WatermarkPoller
	shardIndex int
}

func (s *watermarkPollerShardSource) GetLeaseValidationContext(ctx context.Context) (*object_pb.LeaseValidationContext, error) {
	return s.poller.getLeaseValidationContext(ctx, s.shardIndex)
}

func (s *watermarkPollerShardSource) ReportIncarnationMismatch(leaseValidationContext *object_pb.LeaseValidationContext) {
	s.poller.reportIncarnationMismatch(s.shardIndex, leaseValidationContext)
}
