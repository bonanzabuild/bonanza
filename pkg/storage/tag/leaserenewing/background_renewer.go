package leaserenewing

import (
	"container/list"
	"context"
	"sync"
	"time"

	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	pg_sync "bonanza.build/pkg/sync"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/prometheus/client_golang/prometheus"

	"google.golang.org/grpc/status"
)

var (
	backgroundRenewerPrometheusMetrics sync.Once

	backgroundRenewerDurationSeconds = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "bonanza",
			Subsystem: "tag",
			Name:      "background_lease_renewer_duration_seconds",
			Help:      "Amount of time spent per tag on renewing its lease in the background, in seconds, not including the time spent in the queue. Labeled with whether the lease was renewed (\"Renewed\"), was renewed but remains due for renewal (\"RenewalDue\"), could not be renewed because objects are absent (\"Incomplete\"), or could not be renewed because of an error (\"Failed\").",
			Buckets:   util.DecimalExponentialBuckets(-3, 6, 2),
		},
		[]string{"outcome", "grpc_code"},
	)
	backgroundRenewerQueuedTags = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "bonanza",
			Subsystem: "tag",
			Name:      "background_lease_renewer_queued_tags",
			Help:      "Number of tags that are queued to have their leases renewed in the background, labeled with whether the lease is due for renewal (\"Due\"), the tag is complete in only one of the replicas (\"Degraded\"), or both (\"DegradedAndDue\").",
		},
		[]string{"priority"},
	)
	backgroundRenewerOldestQueuedTimestampSeconds = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Namespace: "bonanza",
			Subsystem: "tag",
			Name:      "background_lease_renewer_oldest_queued_timestamp_seconds",
			Help:      "The time at which the tag that is at the front of the queue of a given priority was added to it, in seconds since the Unix epoch, or zero if the queue is empty. Labeled in the same way as bonanza_tag_background_lease_renewer_queued_tags.",
		},
		[]string{"priority"},
	)
	backgroundRenewerDroppedTags = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "bonanza",
			Subsystem: "tag",
			Name:      "background_lease_renewer_dropped_tags_total",
			Help:      "Number of times the lease of a tag needed to be renewed, but the tag was not queued or was removed from the queue because the queue was full.",
		},
	)
)

// backgroundRenewerPriorities contains the values of the "priority"
// label of metrics for each of the priorities at which tags can be
// enqueued.
var backgroundRenewerPriorities = [...]string{
	tag.LeaseRenewalDue:            "Due",
	tag.LeaseRenewalDegraded:       "Degraded",
	tag.LeaseRenewalDegradedAndDue: "DegradedAndDue",
}

// BackgroundRenewer renews the leases of tags for which this is not
// urgent. Tags are processed in order of decreasing priority. Tags
// having the same priority are processed in the order in which they were
// enqueued.
//
// After an attempt has been made to renew the lease of a tag, requests
// to enqueue the same tag are ignored for some time, unless the tag has
// been updated, or its priority is higher than that of the attempt. This
// prevents tags from being processed over and over again if their leases
// remain due. This may happen if the tag is stored on a storage shard
// whose renewal cutoff is ahead of that of the shards storing the
// objects.
type BackgroundRenewer[TNamespace Namespace[TReference], TReference Reference[TReference], TLease any] struct {
	tagUpdater       tag.Updater[TNamespace, TLease]
	graphRenewer     *GraphRenewer[TReference, TLease]
	clock            clock.Clock
	errorLogger      util.ErrorLogger
	maximumTagsCount int
	retryInterval    time.Duration

	// Fields protected by lock.
	lock             sync.Mutex
	tags             map[backgroundTagKey[TNamespace]]*backgroundTag[TNamespace]
	queues           [len(backgroundRenewerPriorities)]backgroundQueue[TNamespace]
	queuedTagsWakeup pg_sync.ConditionVariable
	processedTags    list.List
}

var _ tag.LeaseRenewalQueue[object.Namespace] = (*BackgroundRenewer[object.Namespace, object.GlobalReference, any])(nil)

// NewBackgroundRenewer creates a BackgroundRenewer that does not have
// any tags queued. ProcessSingleTag() needs to be called repeatedly to
// renew the leases of tags that are enqueued.
//
// The provided GraphRenewer should have been created with renewLeases
// set, as leases that remain valid for some time are left alone
// otherwise. The number of tags that is tracked, either because they
// are queued, being processed, or were processed less than
// retryInterval ago, is limited to maximumTagsCount.
func NewBackgroundRenewer[TNamespace Namespace[TReference], TReference Reference[TReference], TLease any](
	tagUpdater tag.Updater[TNamespace, TLease],
	graphRenewer *GraphRenewer[TReference, TLease],
	clock clock.Clock,
	errorLogger util.ErrorLogger,
	maximumTagsCount int,
	retryInterval time.Duration,
) *BackgroundRenewer[TNamespace, TReference, TLease] {
	backgroundRenewerPrometheusMetrics.Do(func() {
		prometheus.MustRegister(backgroundRenewerDurationSeconds)
		prometheus.MustRegister(backgroundRenewerQueuedTags)
		prometheus.MustRegister(backgroundRenewerOldestQueuedTimestampSeconds)
		prometheus.MustRegister(backgroundRenewerDroppedTags)
	})

	br := &BackgroundRenewer[TNamespace, TReference, TLease]{
		tagUpdater:       tagUpdater,
		graphRenewer:     graphRenewer,
		clock:            clock,
		errorLogger:      errorLogger,
		maximumTagsCount: maximumTagsCount,
		retryInterval:    retryInterval,

		tags: map[backgroundTagKey[TNamespace]]*backgroundTag[TNamespace]{},
	}
	for priority := tag.LeaseRenewalDue; int(priority) < len(br.queues); priority++ {
		label := backgroundRenewerPriorities[priority]
		br.queues[priority].queuedTags = backgroundRenewerQueuedTags.WithLabelValues(label)
		br.queues[priority].oldestQueuedTimestampSeconds = backgroundRenewerOldestQueuedTimestampSeconds.WithLabelValues(label)
	}
	return br
}

// EnqueueLeaseRenewal requests that the lease of a tag is renewed at a
// later point in time. If too many tags are queued already, either the
// request is dropped, or a tag having a lower priority.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) EnqueueLeaseRenewal(namespace TNamespace, key tag.Key, signedValue tag.SignedValue, priority tag.LeaseRenewalPriority) {
	now := br.clock.Now()
	tagKey := backgroundTagKey[TNamespace]{
		namespace: namespace,
		key:       key,
	}

	br.lock.Lock()
	defer br.lock.Unlock()

	// Forget about tags that may be processed once again.
	for e := br.processedTags.Front(); e != nil && !now.Before(e.Value.(*backgroundTag[TNamespace]).retryAfter); e = br.processedTags.Front() {
		br.removeOldestProcessedTagLocked()
	}

	if t, ok := br.tags[tagKey]; ok {
		if signedValue.Value.Timestamp.After(t.signedValue.Value.Timestamp) {
			// The tag was updated since it was enqueued.
			// There is no point in renewing the leases of
			// objects it no longer references.
			t.signedValue = signedValue
		} else if priority <= t.priority {
			return
		}

		// If the tag is currently being processed,
		// ProcessSingleTag() queues it once more. If it is
		// already queued at the same priority, let it retain its
		// position.
		isBeingProcessed := t.queue == nil && t.processedTagsElement == nil
		isQueuedAtPriority := t.queue != nil && t.priority == priority
		t.priority = priority
		if !isBeingProcessed && !isQueuedAtPriority {
			br.detachTagLocked(t)
			br.queueTagLocked(t, now)
		}
		return
	}

	if len(br.tags) >= br.maximumTagsCount && !br.makeSpaceLocked(priority) {
		backgroundRenewerDroppedTags.Inc()
		return
	}
	t := &backgroundTag[TNamespace]{
		backgroundTagKey: tagKey,
		signedValue:      signedValue,
		priority:         priority,
	}
	br.tags[tagKey] = t
	br.queueTagLocked(t, now)
}

// queueTagLocked places a tag at the end of the queue corresponding to
// its priority.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) queueTagLocked(t *backgroundTag[TNamespace], now time.Time) {
	t.queue = &br.queues[t.priority]
	t.queuedAt = now
	t.queueElement = t.queue.tags.PushBack(t)
	t.queue.updateMetrics()
	br.queuedTagsWakeup.Broadcast()
}

// detachTagLocked removes a tag from the queue or list of processed
// tags of which it is part.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) detachTagLocked(t *backgroundTag[TNamespace]) {
	if t.queue != nil {
		t.queue.tags.Remove(t.queueElement)
		t.queue.updateMetrics()
		t.queue = nil
		t.queueElement = nil
	} else {
		br.processedTags.Remove(t.processedTagsElement)
		t.processedTagsElement = nil
	}
}

// makeSpaceLocked stops tracking a tag, so that another tag with a
// given priority can be queued. It returns false if there are no tags
// that have already been processed, or have a lower priority.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) makeSpaceLocked(priority tag.LeaseRenewalPriority) bool {
	if br.processedTags.Len() > 0 {
		br.removeOldestProcessedTagLocked()
		return true
	}
	for i := range br.queues[:priority] {
		if e := br.queues[i].tags.Back(); e != nil {
			t := e.Value.(*backgroundTag[TNamespace])
			br.detachTagLocked(t)
			delete(br.tags, t.backgroundTagKey)
			backgroundRenewerDroppedTags.Inc()
			return true
		}
	}
	return false
}

func (br *BackgroundRenewer[TNamespace, TReference, TLease]) removeOldestProcessedTagLocked() {
	t := br.processedTags.Front().Value.(*backgroundTag[TNamespace])
	br.detachTagLocked(t)
	delete(br.tags, t.backgroundTagKey)
}

// getNextTagLocked returns the tag that needs to be processed next, or
// nil if no tags are queued.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) getNextTagLocked() *backgroundTag[TNamespace] {
	for i := len(br.queues) - 1; i >= 0; i-- {
		if e := br.queues[i].tags.Front(); e != nil {
			return e.Value.(*backgroundTag[TNamespace])
		}
	}
	return nil
}

// ProcessSingleTag waits for a tag to be enqueued, and renews its
// lease. It may be called concurrently to process multiple tags at the
// same time. It returns false once the provided context is canceled.
func (br *BackgroundRenewer[TNamespace, TReference, TLease]) ProcessSingleTag(ctx context.Context) bool {
	br.lock.Lock()
	t := br.getNextTagLocked()
	for t == nil {
		// Upon failure, Wait() returns with the lock released.
		if err := br.queuedTagsWakeup.Wait(ctx, &br.lock); err != nil {
			return false
		}
		t = br.getNextTagLocked()
	}
	br.detachTagLocked(t)
	signedValue, priority := t.signedValue, t.priority
	br.lock.Unlock()

	timeStart := br.clock.Now()
	result, err := renewLeaseOfTag(ctx, br.graphRenewer, br.tagUpdater, t.namespace, t.key, signedValue)
	if ctx.Err() != nil {
		return false
	}
	var outcome string
	switch {
	case err != nil:
		outcome = "Failed"
	case result == nil:
		outcome = "Incomplete"
	case result.RenewalDue:
		outcome = "RenewalDue"
	default:
		outcome = "Renewed"
	}
	now := br.clock.Now()
	backgroundRenewerDurationSeconds.WithLabelValues(outcome, status.Code(err).String()).Observe(now.Sub(timeStart).Seconds())
	if err != nil {
		br.errorLogger.Log(util.StatusWrap(err, "Failed to renew lease of tag in the background"))
	}

	br.lock.Lock()
	defer br.lock.Unlock()
	if t.signedValue.Value.Timestamp.After(signedValue.Value.Timestamp) || t.priority > priority {
		br.queueTagLocked(t, now)
	} else {
		t.retryAfter = now.Add(br.retryInterval)
		t.processedTagsElement = br.processedTags.PushBack(t)
	}
	return true
}

type backgroundTagKey[TNamespace comparable] struct {
	namespace TNamespace
	key       tag.Key
}

// backgroundQueue contains the tags that are queued at a single
// priority.
type backgroundQueue[TNamespace comparable] struct {
	tags list.List

	queuedTags                   prometheus.Gauge
	oldestQueuedTimestampSeconds prometheus.Gauge
}

func (q *backgroundQueue[TNamespace]) updateMetrics() {
	q.queuedTags.Set(float64(q.tags.Len()))
	oldestQueuedTimestamp := 0.0
	if e := q.tags.Front(); e != nil {
		oldestQueuedTimestamp = float64(e.Value.(*backgroundTag[TNamespace]).queuedAt.UnixNano()) / 1e9
	}
	q.oldestQueuedTimestampSeconds.Set(oldestQueuedTimestamp)
}

// backgroundTag contains all state for a single tag that is tracked by
// BackgroundRenewer.
type backgroundTag[TNamespace comparable] struct {
	backgroundTagKey[TNamespace]
	signedValue tag.SignedValue

	// The priority at which the tag is queued, or was queued when
	// the last attempt to renew its lease was made.
	priority tag.LeaseRenewalPriority

	// If the tag is queued, the queue of which it is part, its
	// position in the queue, and the time at which it was added.
	queue        *backgroundQueue[TNamespace]
	queueElement *list.Element
	queuedAt     time.Time

	// If the tag is part of processedTags, its position in the
	// list, and the time at which it may be enqueued once again.
	processedTagsElement *list.Element
	retryAfter           time.Time
}
