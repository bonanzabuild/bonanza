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
	"github.com/prometheus/client_golang/prometheus"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

var (
	watermarkPollerPrometheusMetrics sync.Once

	watermarkPollerAnnouncementsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bonanza",
			Subsystem: "object",
			Name:      "watermark_poller_announcements_total",
			Help:      "Number of times an incarnations hash was to be announced to a storage server, by outcome. Unreachable counts storage servers that were skipped, as they could not be reached while polling.",
		},
		[]string{"outcome"},
	)
	watermarkPollerAnnouncementsAccepted    = watermarkPollerAnnouncementsTotal.WithLabelValues("Accepted")
	watermarkPollerAnnouncementsRejected    = watermarkPollerAnnouncementsTotal.WithLabelValues("Rejected")
	watermarkPollerAnnouncementsFailed      = watermarkPollerAnnouncementsTotal.WithLabelValues("Failed")
	watermarkPollerAnnouncementsUnreachable = watermarkPollerAnnouncementsTotal.WithLabelValues("Unreachable")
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
// incarnation, the watermarks are polled again immediately. Requests
// sent to that storage server wait for this to complete.
//
// The results of polling are only published once polling of all
// storage servers completes, so that requests never combine the
// results of a poll that is in progress with the ones of a previous
// poll.
//
// Requests also contain the time at which the view of the cluster
// underlying the incarnations hash was obtained, so that storage
// servers can reject requests based on outdated views. It is only
// advanced by polls that obtain the incarnations of all storage
// servers: if one could not be reached, its incarnation may have
// changed unobserved, and the view must not be presented as newer than
// those of storage frontends that did observe the change. To keep polls
// from being partial while connections to storage servers that
// restarted are re-established, calls wait for connections to become
// ready, for at most half the polling interval. While a storage server
// remains unreachable, this delays every poll, and the requests waiting
// for it, by that amount.
//
// Storage servers invalidate leases by raising their own watermark
// when they observe a new incarnations hash. Requests carrying it would
// thus provide a watermark of the cluster that doesn't account for
// this, causing storage servers to hand out leases that other storage
// servers already consider invalid. Whenever polling yields a new
// incarnations hash, it is therefore announced to all storage servers
// by calling AnnounceIncarnationsHash(), and published together with
// the watermarks that this returns.
//
// Announcing is best effort. Storage servers that could not be reached
// while polling are not announced to, and the results of polling are
// published even if storage servers fail to process the announcement or
// keep rejecting it, so that requests are not stalled. These storage
// servers invalidate leases upon receiving the first request carrying
// the new incarnations hash, and the watermark of the cluster only
// accounts for that after the next poll. Until then, leases that other
// storage servers hand out may be rejected by them. The incarnations
// hash is announced again during the next poll.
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
	// servers contained in states.
	incarnationsHash []byte
	// The last incarnations hash that was announced to all storage
	// servers successfully. Nil if none has been announced yet, or
	// if announcing the last incarnations hash failed.
	announcedIncarnationsHash []byte
	// The incarnations hash that the poll in progress is announcing,
	// if any.
	announcingIncarnationsHash []byte
	// Whether a storage server rejected a request since the last
	// poll started. Storage servers may then have observed another
	// incarnations hash (e.g., provided by another storage
	// frontend), meaning that the announced incarnations hash
	// needs to be announced again.
	reannounce bool
	// The watermark of the cluster, computed from states. Nil if
	// no poll has obtained the incarnations of all storage servers
	// yet.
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
	// The incarnation of the storage server.
	incarnation []byte
	// The time at which the watermark was obtained, according to
	// the clock of the storage server, during the last poll that
	// obtained the incarnations of all storage servers. Nil if no
	// such poll has completed yet.
	viewObtainedAt *timestamppb.Timestamp
	// If non-zero, the storage server reported that its incarnation
	// differs from the one above. Requests sent to the storage
	// server need to wait for the poll with this number to
	// complete.
	refreshByPoll uint64
}

// NewWatermarkPoller creates a WatermarkPoller that polls the
// watermarks of the provided storage servers. Run() needs to be called
// to perform the actual polling.
func NewWatermarkPoller(shards []WatermarkPollerShard, clock clock.Clock, interval time.Duration, errorLogger util.ErrorLogger) *WatermarkPoller {
	watermarkPollerPrometheusMetrics.Do(func() {
		prometheus.MustRegister(watermarkPollerAnnouncementsTotal)
	})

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
// oldest of the watermarks was requested. It returns false if no poll
// has obtained the incarnations of all storage servers yet, as an
// incomplete view of the cluster can't be given a time at which it was
// obtained.
func getClusterWatermark(states []shardState) (*object_pb.Watermark, time.Time, bool) {
	var oldestRequestedAt time.Time
	var highestWatermark, oldestObtainedAt *timestamppb.Timestamp
	for _, state := range states {
		if state.viewObtainedAt == nil {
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
// watermarks or the incarnation of the storage server need to be polled
// before it can be computed.
func (p *WatermarkPoller) getLeaseValidationContextLocked(shardIndex int, now time.Time) (*object_pb.LeaseValidationContext, bool) {
	if p.clusterWatermark == nil {
		return nil, false
	}
	leaseValidationContext := p.leaseValidationContexts[shardIndex]
	if leaseValidationContext == nil {
		leaseValidationContext = object_pb.LeaseValidationContext_builder{
			Watermark:                  p.clusterWatermark,
			IncarnationsHash:           p.incarnationsHash,
			ExpectedIncarnation:        p.states[shardIndex].incarnation,
			IncarnationsHashObtainedAt: p.states[shardIndex].viewObtainedAt,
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
		return nil, status.Error(codes.Unavailable, "Watermarks of one or more storage servers have not been obtained yet")
	}
	return leaseValidationContext, nil
}

// reportIncarnationMismatch is called when a storage server reports
// that a request was intended for another incarnation, or that the
// view of the cluster is outdated. It causes the incarnation of the
// storage server to be polled again. As the storage server may have
// observed another incarnations hash in the meantime, the current
// incarnations hash is announced again as well.
func (p *WatermarkPoller) reportIncarnationMismatch(shardIndex int, leaseValidationContext *object_pb.LeaseValidationContext) {
	p.lock.Lock()
	defer p.lock.Unlock()
	state := &p.states[shardIndex]
	if !bytes.Equal(state.incarnation, leaseValidationContext.GetExpectedIncarnation()) ||
		!bytes.Equal(p.incarnationsHash, leaseValidationContext.GetIncarnationsHash()) {
		// Results of polling were published since the request
		// was sent. It can be retried using those.
		return
	}
	if p.announcingIncarnationsHash != nil {
		// The request was likely rejected because the storage
		// server already processed the announcement in
		// progress. Let it wait for the announcement to
		// complete, without polling and announcing again.
		if state.refreshByPoll == 0 {
			state.refreshByPoll = p.pollsStarted
		}
		return
	}
	p.reannounce = true
	if state.refreshByPoll == 0 {
		state.refreshByPoll = p.pollsStarted + 1
		p.wakeupLocked()
	}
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

// parseGetWatermarkResponse extracts the watermark and the time at
// which it was obtained from a response returned by a storage server.
func parseGetWatermarkResponse(response *object_pb.GetWatermarkResponse) (*timestamppb.Timestamp, *timestamppb.Timestamp, error) {
	watermark := response.GetWatermark()
	if err := watermark.GetObtainedAt().CheckValid(); err != nil {
		return nil, nil, util.StatusWrapWithCode(err, codes.Internal, "Invalid time at which the watermark was obtained")
	}
	watermarkTime := watermark.GetWatermark()
	if watermarkTime != nil {
		if err := watermarkTime.CheckValid(); err != nil {
			return nil, nil, util.StatusWrapWithCode(err, codes.Internal, "Invalid watermark")
		}
	}
	return watermarkTime, watermark.GetObtainedAt(), nil
}

// forEachShard calls a function against all storage servers for which
// call is true, in parallel, and waits for them to complete. Calls are
// given a context that waits for connections to storage servers to
// become ready, bounded by a deadline of half the polling interval.
func (p *WatermarkPoller) forEachShard(ctx context.Context, call []bool, f func(ctx context.Context, i int)) {
	var wg sync.WaitGroup
	for i := range p.shards {
		if call[i] {
			wg.Add(1)
			go func() {
				defer wg.Done()
				callCtx, cancel := p.clock.NewContextWithTimeout(ctx, p.interval/2)
				defer cancel()
				f(callCtx, i)
			}()
		}
	}
	wg.Wait()
}

// getWatermarks calls GetWatermark() against all storage servers, and
// updates their states in place. If the watermark of a storage server
// cannot be obtained, the one obtained previously is retained. It
// returns which storage servers could be reached.
func (p *WatermarkPoller) getWatermarks(ctx context.Context, states []shardState) []bool {
	all := make([]bool, len(p.shards))
	for i := range all {
		all[i] = true
	}
	reachable := make([]bool, len(p.shards))
	p.forEachShard(ctx, all, func(callCtx context.Context, i int) {
		requestedAt := p.clock.Now()
		response, err := p.shards[i].Client.GetWatermark(callCtx, &emptypb.Empty{}, grpc.WaitForReady(true))
		var watermark, obtainedAt *timestamppb.Timestamp
		if err == nil {
			watermark, obtainedAt, err = parseGetWatermarkResponse(response)
		}
		if err != nil {
			if ctx.Err() == nil {
				p.errorLogger.Log(util.StatusWrapf(err, "Failed to obtain watermark of shard %#v", p.shards[i].Name))
			}
			return
		}
		state := &states[i]
		state.requestedAt = requestedAt
		state.watermark = watermark
		state.obtainedAt = obtainedAt
		state.incarnation = response.GetIncarnation()
		reachable[i] = true
	})
	return reachable
}

// announceIncarnationsHash announces an incarnations hash to all
// storage servers that could be reached while polling, causing them to
// invalidate leases. As the watermarks returned account for this, the
// states of the storage servers are updated accordingly.
//
// It returns whether announcing succeeded for all storage servers, and
// whether one or more storage servers rejected it, because their
// incarnation changed or because they observed a newer view of the
// cluster.
func (p *WatermarkPoller) announceIncarnationsHash(ctx context.Context, states []shardState, reachable []bool, incarnationsHash []byte) (succeeded, rejected bool) {
	clusterWatermark, _, ok := getClusterWatermark(states)
	if !ok {
		// Requests can't be sent without a complete view of
		// the cluster, so there's no need to announce.
		return false, false
	}

	errs := make([]error, len(p.shards))
	p.forEachShard(ctx, reachable, func(callCtx context.Context, i int) {
		requestedAt := p.clock.Now()
		state := &states[i]
		response, err := p.shards[i].Client.AnnounceIncarnationsHash(callCtx, object_pb.LeaseValidationContext_builder{
			Watermark:                  clusterWatermark,
			IncarnationsHash:           incarnationsHash,
			ExpectedIncarnation:        state.incarnation,
			IncarnationsHashObtainedAt: state.viewObtainedAt,
		}.Build(), grpc.WaitForReady(true))
		var watermark, obtainedAt *timestamppb.Timestamp
		if err == nil {
			watermark, obtainedAt, err = parseGetWatermarkResponse(response)
		}
		if err != nil {
			errs[i] = err
			return
		}
		state.requestedAt = requestedAt
		state.watermark = watermark
		state.obtainedAt = obtainedAt
	})

	succeeded = true
	for i, err := range errs {
		if !reachable[i] {
			succeeded = false
			watermarkPollerAnnouncementsUnreachable.Inc()
		} else if err == nil {
			watermarkPollerAnnouncementsAccepted.Inc()
		} else {
			succeeded = false
			if status.Code(err) == codes.FailedPrecondition {
				rejected = true
				watermarkPollerAnnouncementsRejected.Inc()
				p.errorLogger.Log(util.StatusWrapf(err, "Shard %#v rejected announcement of incarnations hash %x", p.shards[i].Name, incarnationsHash))
			} else {
				watermarkPollerAnnouncementsFailed.Inc()
				if ctx.Err() == nil {
					p.errorLogger.Log(util.StatusWrapf(err, "Failed to announce incarnations hash %x to shard %#v", incarnationsHash, p.shards[i].Name))
				}
			}
		}
	}
	return succeeded, rejected
}

// pollOnce obtains the watermarks and incarnations of all storage
// servers in parallel. If this yields an incarnations hash that has not
// been announced, it is announced before the results are published.
func (p *WatermarkPoller) pollOnce(ctx context.Context) {
	p.lock.Lock()
	p.pollsStarted++
	states := append([]shardState(nil), p.states...)
	announcedIncarnationsHash := p.announcedIncarnationsHash
	if p.reannounce {
		announcedIncarnationsHash = nil
		p.reannounce = false
	}
	p.lock.Unlock()

	var incarnationsHash []byte
	for attempt := 0; ; attempt++ {
		// If polling starts over, the time at which the view of
		// the cluster was obtained is advanced by any attempt
		// that reached all storage servers, and retained by
		// subsequent attempts that didn't.
		reachable := p.getWatermarks(ctx, states)
		complete := !slices.Contains(reachable, false)
		if complete {
			for i := range states {
				states[i].viewObtainedAt = states[i].obtainedAt
			}
		}

		incarnationsHash = p.computeIncarnationsHash(states)
		if bytes.Equal(incarnationsHash, announcedIncarnationsHash) {
			break
		}
		p.lock.Lock()
		p.announcingIncarnationsHash = incarnationsHash
		p.lock.Unlock()
		succeeded, rejected := p.announceIncarnationsHash(ctx, states, reachable, incarnationsHash)
		if succeeded {
			announcedIncarnationsHash = incarnationsHash
			break
		}
		announcedIncarnationsHash = nil
		// A storage server may reject the announcement because
		// its incarnation changed, or because another storage
		// frontend provided a newer view. Start over to obtain
		// a newer view, unless one of the storage servers could
		// not be reached, as that would wait for it once more.
		if !rejected || !complete || ctx.Err() != nil {
			break
		}
		if attempt >= object.MaximumIncarnationMismatchRetries {
			p.errorLogger.Log(status.Errorf(codes.FailedPrecondition, "Failed to announce incarnations hash %x, as one or more shards kept rejecting it", incarnationsHash))
			break
		}
	}

	// Publish the results, and unblock requests that are waiting
	// for the watermarks to be polled. This is also done if polling
	// failed, as requests are likely to fail in that case as well.
	p.lock.Lock()
	for i, state := range states {
		published := &p.states[i]
		published.requestedAt = state.requestedAt
		published.watermark = state.watermark
		published.obtainedAt = state.obtainedAt
		published.incarnation = state.incarnation
		published.viewObtainedAt = state.viewObtainedAt
	}
	p.incarnationsHash = incarnationsHash
	p.announcedIncarnationsHash = announcedIncarnationsHash
	p.announcingIncarnationsHash = nil
	p.clusterWatermark, p.oldestRequestedAt, _ = getClusterWatermark(p.states)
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
			// immediately if a storage server reported that
			// its incarnation changed.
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
