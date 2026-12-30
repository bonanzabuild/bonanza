package leaserenewing_test

import (
	"context"
	"testing"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	"bonanza.build/pkg/storage/tag/leaserenewing"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"go.uber.org/mock/gomock"
)

// getBackgroundRenewerQueueMetrics returns the metrics of the queue of
// tags having a given priority, and the number of tags that were dropped
// from any of the queues.
func getBackgroundRenewerQueueMetrics(t *testing.T, priority string) (queued, oldestQueuedTimestamp, dropped float64) {
	metricFamilies, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	for _, metricFamily := range metricFamilies {
		for _, metric := range metricFamily.GetMetric() {
			switch metricFamily.GetName() {
			case "bonanza_tag_background_lease_renewer_queued_tags":
				if metric.GetLabel()[0].GetValue() == priority {
					queued = metric.GetGauge().GetValue()
				}
			case "bonanza_tag_background_lease_renewer_oldest_queued_timestamp_seconds":
				if metric.GetLabel()[0].GetValue() == priority {
					oldestQueuedTimestamp = metric.GetGauge().GetValue()
				}
			case "bonanza_tag_background_lease_renewer_dropped_tags_total":
				dropped = metric.GetCounter().GetValue()
			}
		}
	}
	return queued, oldestQueuedTimestamp, dropped
}

func TestBackgroundRenewer(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	tagStore := NewMockTagStore(ctrl)
	objectUploader := NewMockObjectUploader(ctrl)
	now := time.Unix(1000, 0)
	clock := NewMockClock(ctrl)
	clock.EXPECT().Now().DoAndReturn(func() time.Time { return now }).AnyTimes()
	errorLogger := NewMockErrorLogger(ctrl)
	renewer := leaserenewing.NewBackgroundRenewer[object.Namespace, object.GlobalReference, any](
		tagStore,
		leaserenewing.NewGraphRenewer[object.GlobalReference, any](
			objectUploader,
			semaphore.NewWeighted(1),
			object.NewLimit(&object_pb.Limit{}),
			/* renewLeases = */ true,
		),
		clock,
		errorLogger,
		/* maximumTagsCount = */ 2,
		/* retryInterval = */ time.Minute,
	)

	namespace := util.Must(object.NewNamespace(object_pb.Namespace_builder{
		InstanceName:    "hello/world",
		ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
	}.Build()))
	key1 := tag.Key{Hash: [...]byte{1, 31: 0}}
	key2 := tag.Key{Hash: [...]byte{2, 31: 0}}
	key3 := tag.Key{Hash: [...]byte{3, 31: 0}}
	reference1 := object.MustNewSHA256V1LocalReference("0000000000000000000000000000000000000000000000000000000000000001", 100, 0, 0, 0)
	reference2 := object.MustNewSHA256V1LocalReference("0000000000000000000000000000000000000000000000000000000000000002", 100, 0, 0, 0)
	signedValue1 := tag.SignedValue{Value: tag.Value{Reference: reference1, Timestamp: time.Unix(900, 0)}}
	signedValue2 := tag.SignedValue{Value: tag.Value{Reference: reference2, Timestamp: time.Unix(901, 0)}}

	expectRenewal := func(reference object.LocalReference, result object.UploadObjectResult[any], err error) *gomock.Call {
		// Leases that are due for renewal should be renewed,
		// even if they are still valid.
		return objectUploader.EXPECT().
			UploadObject(gomock.Any(), namespace.WithLocalReference(reference), nil, nil, false /* renewLeases = */, true).
			Return(result, err)
	}
	complete := object.UploadObjectComplete[any]{Lease: "Lease"}

	_, _, droppedBefore := getBackgroundRenewerQueueMetrics(t, "Due")

	// Enqueueing the same tag repeatedly should only cause its
	// lease to be renewed once, using the most recent value.
	renewer.EnqueueLeaseRenewal(namespace, key1, signedValue1, tag.LeaseRenewalDue)
	now = time.Unix(1001, 0)
	renewer.EnqueueLeaseRenewal(namespace, key2, signedValue1, tag.LeaseRenewalDue)
	renewer.EnqueueLeaseRenewal(namespace, key1, signedValue2, tag.LeaseRenewalDue)
	renewer.EnqueueLeaseRenewal(namespace, key1, signedValue1, tag.LeaseRenewalDue)

	// Additional tags should be dropped if the queue is full.
	renewer.EnqueueLeaseRenewal(namespace, key3, signedValue1, tag.LeaseRenewalDue)
	queued, oldestQueuedTimestamp, dropped := getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 2.0, queued)
	require.Equal(t, 1000.0, oldestQueuedTimestamp)
	require.Equal(t, droppedBefore+1, dropped)

	// Tags should be processed in the order in which they were
	// enqueued. Failures should not prevent processing of others.
	gomock.InOrder(
		expectRenewal(reference2, complete, nil),
		tagStore.EXPECT().UpdateTag(ctx, namespace, key1, signedValue2, "Lease"),
	)
	require.True(t, renewer.ProcessSingleTag(ctx))
	queued, oldestQueuedTimestamp, _ = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 1.0, queued)
	require.Equal(t, 1001.0, oldestQueuedTimestamp)

	gomock.InOrder(
		expectRenewal(reference1, nil, status.Error(codes.Unavailable, "Server offline")),
		errorLogger.EXPECT().Log(testutil.EqPrefixedStatus(status.Error(codes.Unavailable, "Failed to renew lease of tag in the background: Failed to obtain lease for object with reference "))),
	)
	require.True(t, renewer.ProcessSingleTag(ctx))
	queued, oldestQueuedTimestamp, _ = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 0.0, queued)
	require.Equal(t, 0.0, oldestQueuedTimestamp)

	// Tags that were processed recently should not be enqueued
	// again.
	now = now.Add(time.Minute - 1)
	renewer.EnqueueLeaseRenewal(namespace, key2, signedValue1, tag.LeaseRenewalDue)
	queued, _, _ = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 0.0, queued)

	// They should not prevent other tags from being enqueued
	// either. If needed, the tag that was processed the longest
	// time ago is forgotten.
	renewer.EnqueueLeaseRenewal(namespace, key3, signedValue1, tag.LeaseRenewalDue)
	renewer.EnqueueLeaseRenewal(namespace, key2, signedValue1, tag.LeaseRenewalDue)
	queued, _, dropped = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 1.0, queued)
	require.Equal(t, droppedBefore+1, dropped)

	// Once the interval has passed, they can be enqueued again.
	now = now.Add(1)
	renewer.EnqueueLeaseRenewal(namespace, key2, signedValue2, tag.LeaseRenewalDue)
	queued, _, _ = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 2.0, queued)

	// If objects are absent, the tag must not be updated.
	expectRenewal(reference1, object.UploadObjectMissing[any]{}, nil)
	require.True(t, renewer.ProcessSingleTag(ctx))
	gomock.InOrder(
		expectRenewal(reference2, complete, nil),
		tagStore.EXPECT().UpdateTag(ctx, namespace, key2, signedValue2, "Lease"),
	)
	require.True(t, renewer.ProcessSingleTag(ctx))

	// If a tag is updated, its new value should be processed without
	// waiting for the interval to pass. This also applies if the
	// update takes place while the previous value is being processed.
	signedValue3 := tag.SignedValue{Value: tag.Value{Reference: reference1, Timestamp: time.Unix(902, 0)}}
	signedValue4 := tag.SignedValue{Value: tag.Value{Reference: reference2, Timestamp: time.Unix(903, 0)}}
	renewer.EnqueueLeaseRenewal(namespace, key2, signedValue3, tag.LeaseRenewalDue)
	gomock.InOrder(
		expectRenewal(reference1, complete, nil),
		tagStore.EXPECT().UpdateTag(ctx, namespace, key2, signedValue3, "Lease").
			Do(func(context.Context, object.Namespace, tag.Key, tag.SignedValue, any) {
				renewer.EnqueueLeaseRenewal(namespace, key2, signedValue4, tag.LeaseRenewalDue)
			}),
		expectRenewal(reference2, complete, nil),
		tagStore.EXPECT().UpdateTag(ctx, namespace, key2, signedValue4, "Lease"),
	)
	require.True(t, renewer.ProcessSingleTag(ctx))
	require.True(t, renewer.ProcessSingleTag(ctx))
	queued, _, _ = getBackgroundRenewerQueueMetrics(t, "Due")
	require.Equal(t, 0.0, queued)

	// Processing should stop if the context is canceled.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	require.False(t, renewer.ProcessSingleTag(canceledCtx))
}

func TestBackgroundRenewerPriorities(t *testing.T) {
	ctrl, ctx := gomock.WithContext(context.Background(), t)

	tagStore := NewMockTagStore(ctrl)
	objectUploader := NewMockObjectUploader(ctrl)
	now := time.Unix(1000, 0)
	clock := NewMockClock(ctrl)
	clock.EXPECT().Now().DoAndReturn(func() time.Time { return now }).AnyTimes()
	renewer := leaserenewing.NewBackgroundRenewer[object.Namespace, object.GlobalReference, any](
		tagStore,
		leaserenewing.NewGraphRenewer[object.GlobalReference, any](
			objectUploader,
			semaphore.NewWeighted(1),
			object.NewLimit(&object_pb.Limit{}),
			/* renewLeases = */ true,
		),
		clock,
		NewMockErrorLogger(ctrl),
		/* maximumTagsCount = */ 4,
		/* retryInterval = */ time.Minute,
	)

	namespace := util.Must(object.NewNamespace(object_pb.Namespace_builder{
		InstanceName:    "hello/world",
		ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
	}.Build()))
	reference := object.MustNewSHA256V1LocalReference("0000000000000000000000000000000000000000000000000000000000000001", 100, 0, 0, 0)
	oldSignedValue := tag.SignedValue{Value: tag.Value{Reference: reference, Timestamp: time.Unix(900, 0)}}
	newSignedValue := tag.SignedValue{Value: tag.Value{Reference: reference, Timestamp: time.Unix(901, 0)}}
	newestSignedValue := tag.SignedValue{Value: tag.Value{Reference: reference, Timestamp: time.Unix(902, 0)}}
	enqueue := func(i byte, signedValue tag.SignedValue, priority tag.LeaseRenewalPriority) {
		renewer.EnqueueLeaseRenewal(namespace, tag.Key{Hash: [...]byte{i, 31: 0}}, signedValue, priority)
	}
	requireProcessed := func(i byte, signedValue tag.SignedValue, whileProcessing func()) {
		objectUploader.EXPECT().
			UploadObject(gomock.Any(), namespace.WithLocalReference(reference), nil, nil, false /* renewLeases = */, true).
			Return(object.UploadObjectComplete[any]{Lease: "Lease"}, nil)
		tagStore.EXPECT().UpdateTag(ctx, namespace, tag.Key{Hash: [...]byte{i, 31: 0}}, signedValue, "Lease").
			Do(func(context.Context, object.Namespace, tag.Key, tag.SignedValue, any) { whileProcessing() })
		require.True(t, renewer.ProcessSingleTag(ctx))
	}
	requireQueued := func(due, degraded, degradedAndDue, dropped float64) {
		for priority, expected := range map[string]float64{
			"Due":            due,
			"Degraded":       degraded,
			"DegradedAndDue": degradedAndDue,
		} {
			queued, _, actualDropped := getBackgroundRenewerQueueMetrics(t, priority)
			require.Equal(t, expected, queued, priority)
			require.Equal(t, dropped, actualDropped)
		}
	}
	_, _, dropped := getBackgroundRenewerQueueMetrics(t, "Due")

	// Tags should be processed in order of decreasing priority. If
	// it turns out that a tag that is already queued has a higher
	// priority, it should be moved. The opposite should not happen,
	// unless the tag was updated.
	enqueue(1, oldSignedValue, tag.LeaseRenewalDue)
	enqueue(2, oldSignedValue, tag.LeaseRenewalDegraded)
	enqueue(3, oldSignedValue, tag.LeaseRenewalDegradedAndDue)
	enqueue(4, oldSignedValue, tag.LeaseRenewalDue)
	requireQueued(2, 1, 1, dropped)
	now = time.Unix(1001, 0)
	enqueue(4, oldSignedValue, tag.LeaseRenewalDegraded)
	enqueue(2, oldSignedValue, tag.LeaseRenewalDue)
	requireQueued(1, 2, 1, dropped)
	enqueue(3, newSignedValue, tag.LeaseRenewalDue)
	requireQueued(2, 2, 0, dropped)
	_, oldestQueuedTimestamp, _ := getBackgroundRenewerQueueMetrics(t, "Degraded")
	require.Equal(t, 1000.0, oldestQueuedTimestamp)
	requireProcessed(2, oldSignedValue, func() {})
	_, oldestQueuedTimestamp, _ = getBackgroundRenewerQueueMetrics(t, "Degraded")
	require.Equal(t, 1001.0, oldestQueuedTimestamp)
	requireProcessed(4, oldSignedValue, func() {})
	requireProcessed(1, oldSignedValue, func() {})
	requireProcessed(3, newSignedValue, func() {})
	requireQueued(0, 0, 0, dropped)

	// Even if a tag was processed recently, it should be processed
	// once more if it is enqueued at a higher priority. The attempt
	// that was made previously may have preceded the event that
	// caused the priority to be raised.
	enqueue(1, oldSignedValue, tag.LeaseRenewalDue)
	requireQueued(0, 0, 0, dropped)
	enqueue(1, oldSignedValue, tag.LeaseRenewalDegraded)
	requireQueued(0, 1, 0, dropped)
	requireProcessed(1, oldSignedValue, func() {
		// Being processed at the same priority already.
		enqueue(1, oldSignedValue, tag.LeaseRenewalDegraded)
	})
	requireQueued(0, 0, 0, dropped)

	// The same holds if this happens while the tag is being
	// processed. It should also apply to values that were provided
	// while the previous one was still being processed.
	enqueue(1, newSignedValue, tag.LeaseRenewalDue)
	requireProcessed(1, newSignedValue, func() {
		enqueue(1, newSignedValue, tag.LeaseRenewalDegraded)
	})
	requireQueued(0, 1, 0, dropped)
	requireProcessed(1, newSignedValue, func() {
		enqueue(1, newestSignedValue, tag.LeaseRenewalDue)
		enqueue(1, newestSignedValue, tag.LeaseRenewalDegradedAndDue)
	})
	requireQueued(0, 0, 1, dropped)
	requireProcessed(1, newestSignedValue, func() {})
	requireQueued(0, 0, 0, dropped)

	// If there is no space for additional tags, ones that have been
	// processed should be forgotten. If there are none, the one that
	// would be processed last should be dropped in favor of tags
	// having a higher priority. Tags having the same or a lower
	// priority as all others should be dropped immediately.
	enqueue(5, oldSignedValue, tag.LeaseRenewalDue)
	enqueue(6, oldSignedValue, tag.LeaseRenewalDue)
	enqueue(7, oldSignedValue, tag.LeaseRenewalDegraded)
	enqueue(8, oldSignedValue, tag.LeaseRenewalDegraded)
	enqueue(9, oldSignedValue, tag.LeaseRenewalDue)
	requireQueued(2, 2, 0, dropped+1)
	enqueue(9, oldSignedValue, tag.LeaseRenewalDegraded)
	requireQueued(1, 3, 0, dropped+2)
	enqueue(10, oldSignedValue, tag.LeaseRenewalDegradedAndDue)
	requireQueued(0, 3, 1, dropped+3)
	enqueue(11, oldSignedValue, tag.LeaseRenewalDegraded)
	requireQueued(0, 3, 1, dropped+4)
	enqueue(11, oldSignedValue, tag.LeaseRenewalDegradedAndDue)
	requireQueued(0, 2, 2, dropped+5)
	requireProcessed(10, oldSignedValue, func() {})
	requireProcessed(11, oldSignedValue, func() {})
	requireProcessed(7, oldSignedValue, func() {})
	requireProcessed(8, oldSignedValue, func() {})
}
