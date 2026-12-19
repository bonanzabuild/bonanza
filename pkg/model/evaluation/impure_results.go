package evaluation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"log"
	"slices"
	"sync"
	"sync/atomic"

	model_core "bonanza.build/pkg/model/core"
	model_tag "bonanza.build/pkg/model/tag"
	model_evaluation_cache_pb "bonanza.build/pkg/proto/model/evaluation/cache"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/prometheus/client_golang/prometheus"

	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var (
	impureResultsPrometheusMetrics sync.Once

	impureResultsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: "bonanza",
			Subsystem: "evaluation",
			Name:      "impure_results_total",
			Help:      "Number of graphlets and values of keys of functions that are not pure that were written to the cache, partitioned by whether storage kept a value having the same reference, a value written by another build describing the same outcome or a different one, or an entry of another kind, which results cannot replace, or rejected the value.",
		},
		[]string{"outcome"},
	)
	impureResultsSameReference    = impureResultsTotal.WithLabelValues("same_reference")
	impureResultsSameOutcome      = impureResultsTotal.WithLabelValues("same_outcome")
	impureResultsDifferentOutcome = impureResultsTotal.WithLabelValues("different_outcome")
	impureResultsDifferentKind    = impureResultsTotal.WithLabelValues("different_kind")
	impureResultsRejected         = impureResultsTotal.WithLabelValues("rejected")

	supersededEvaluationRestartsTotal = prometheus.NewCounter(
		prometheus.CounterOpts{
			Namespace: "bonanza",
			Subsystem: "evaluation",
			Name:      "superseded_evaluation_restarts_total",
			Help:      "Number of times evaluations were restarted, because storage kept values of keys of functions that are not pure that other builds wrote, describing different outcomes.",
		},
	)
)

func registerImpureResultsMetrics() {
	impureResultsPrometheusMetrics.Do(func() {
		prometheus.MustRegister(impureResultsTotal)
		prometheus.MustRegister(supersededEvaluationRestartsTotal)
	})
}

// receiveImpureResult is called when storage has processed the write
// of a graphlet or value of a key of a function that is not pure,
// providing the reference of the value that storage kept. If it
// differs from the one that was written, another build wrote a
// different value first. That build and subsequent builds obtain the
// other value, while this build continues to use its own.
//
// Values may differ without describing different outcomes (e.g., if
// they record which worker executed a command). The value that storage
// kept then names how the same outcome was obtained first, and nothing
// needs to happen. Otherwise, the evaluation is superseded (see
// supersedeLocked()). As this requires reading the value that storage
// kept, it is compared in the background.
//
// Storage may also keep an entry of another kind that was written
// without an epoch (e.g., a list of missing dependencies of another
// evaluation of the key), which results cannot replace. Such entries
// lead lookups elsewhere, as opposed to providing another value.
//
// Storage may also have rejected the value (e.g., because the clock of
// this process is ahead of the one of storage), in which case err is
// set.
//
// Deep entries for the empty stop set list the values of such keys
// that the evaluation used (see verifyImpureResults()). They are only
// written once storage has reported which values it kept, and only if
// it kept the ones the evaluation wrote.
func (rc *RecursiveComputer[TReference, TMetadata]) receiveImpureResult(ks *KeyState[TReference, TMetadata], tagKeyHash model_tag.DecodableKeyHash, written, kept TReference, keptIsResult bool, err error) {
	lost := true
	if err != nil {
		impureResultsRejected.Inc()
	} else if bytes.Equal(written.GetRawReference(), kept.GetRawReference()) {
		impureResultsSameReference.Inc()
		lost = false
	} else if keptIsResult {
		rc.compareOutcomesInBackground(ks, tagKeyHash, kept, func(ctx context.Context) (model_core.TopLevelMessage[[]byte, TReference], error) {
			rc.lock.RLock()
			valueState := ks.valueState
			rc.lock.RUnlock()
			return valueState.getValue(ctx, rc)
		})
	} else {
		impureResultsDifferentKind.Inc()
	}

	rc.lock.Lock()
	ks.impurePendingResults--
	if lost {
		ks.impureResultsLost = true
	}
	rc.uploadedKeysCount++
	rc.uploadedKeysWait.Broadcast()
	rc.lock.Unlock()
}

// compareOutcomesInBackground compares a value of a key of a function
// that is not pure that the evaluation obtained or computed with
// another value of the key, contained in a LookupResult. If they don't
// describe the same outcome, the evaluation is superseded.
func (rc *RecursiveComputer[TReference, TMetadata]) compareOutcomesInBackground(ks *KeyState[TReference, TMetadata], tagKeyHash model_tag.DecodableKeyHash, other TReference, getOwnValue func(ctx context.Context) (model_core.TopLevelMessage[[]byte, TReference], error)) {
	rc.background.Add(1)
	go func() {
		defer rc.background.Done()
		ctx := rc.backgroundContext
		sameOutcome, err := func() (bool, error) {
			ownValue, err := getOwnValue(ctx)
			if err != nil {
				return false, util.StatusWrap(err, "Failed to obtain value used by this evaluation")
			}
			return rc.haveSameOutcome(ctx, ks, ownValue, model_core.CopyDecodable(tagKeyHash, other))
		}()
		if err != nil {
			log.Printf("Failed to compare the outcome of a value of a key of a function that is not pure that another build wrote with the one used by this evaluation, assuming the outcomes differ: %s", err)
		}
		if sameOutcome {
			impureResultsSameOutcome.Inc()
		} else {
			impureResultsDifferentOutcome.Inc()
			rc.lock.Lock()
			rc.supersedeLocked()
			rc.lock.Unlock()
		}
	}()
}

// haveSameOutcome returns whether a value of a key of a function that
// is not pure that the evaluation used describes the same outcome as
// the value contained in another LookupResult of the key.
func (rc *RecursiveComputer[TReference, TMetadata]) haveSameOutcome(ctx context.Context, ks *KeyState[TReference, TMetadata], ownValue model_core.TopLevelMessage[[]byte, TReference], otherReference model_core.Decodable[TReference]) (bool, error) {
	otherLookupResult, err := rc.lookupResultReader.ReadObject(ctx, otherReference)
	if err != nil {
		return false, util.StatusWrap(err, "Failed to read other value")
	}
	var otherValue model_core.TopLevelMessage[[]byte, TReference]
	switch otherLookupResult.Message.WhichResult() {
	case model_evaluation_cache_pb.LookupResult_HitGraphlet_case:
		evaluation, err := GraphletGetEvaluation(ctx, rc.graphletReader, model_core.Nested(otherLookupResult, otherLookupResult.Message.GetHitGraphlet()))
		if err != nil {
			return false, util.StatusWrap(err, "Failed to read other graphlet")
		}
		otherValue, err = model_core.FlattenOpaque(model_core.Nested(evaluation, evaluation.Message.GetValue()))
		if err != nil {
			return false, util.StatusWrap(err, "Invalid value in other graphlet")
		}
	case model_evaluation_cache_pb.LookupResult_HitValue_case:
		otherValue, err = model_core.FlattenOpaque(model_core.Nested(otherLookupResult, otherLookupResult.Message.GetHitValue()))
		if err != nil {
			return false, util.StatusWrap(err, "Invalid other value")
		}
	default:
		return false, status.Error(codes.InvalidArgument, "Other LookupResult contains no graphlet or value")
	}

	if bytes.Equal(ownValue.Message, otherValue.Message) && haveSameOutgoingReferences(ownValue.OutgoingReferences, otherValue.OutgoingReferences) {
		return true, nil
	}
	key, err := rc.GetKeyStateKeyMessage(ctx, ks)
	if err != nil {
		return false, err
	}
	return rc.base.CompareOutcomes(ctx, key, ownValue, otherValue, rc.newEnvironment(ctx, ks))
}

// haveSameOutgoingReferences returns whether two lists of outgoing
// references refer to the same objects.
func haveSameOutgoingReferences[TReference object.BasicReference](a, b object.OutgoingReferences[TReference]) bool {
	if a.GetDegree() != b.GetDegree() {
		return false
	}
	for i := range a.GetDegree() {
		if a.GetOutgoingReference(i).GetLocalReference() != b.GetOutgoingReference(i).GetLocalReference() {
			return false
		}
	}
	return true
}

// supersedeLocked is called if storage reported that it kept a value
// of a key of a function that is not pure that another build wrote,
// describing another outcome than the value this evaluation wrote, or
// if the evaluation obtained values describing different outcomes for
// a key. The evaluation is superseded: continuing it only yields
// results that other builds won't use, while those builds compute the
// same keys from the value that storage kept. No more keys are
// evaluated, so that the evaluation can be restarted (see
// evaluateRestartingIfSuperseded()). Keys that are being evaluated
// (e.g., running actions) are permitted to complete, so that their
// results can be uploaded and used by the restarted evaluation.
//
// TODO: Cancel actions whose results will be discarded on completion
// (e.g., ones whose inputs contain outputs of an action whose outcome
// was superseded), as the restarted evaluation does not request them.
func (rc *RecursiveComputer[TReference, TMetadata]) supersedeLocked() {
	if rc.superseded || rc.restartsDisabled {
		return
	}
	rc.superseded = true
	for rceq := range rc.evaluationQueues {
		rceq.queuedKeysWait.Broadcast()
	}
	rc.closeDrainedIfSupersededLocked()
}

// closeDrainedIfSupersededLocked closes the channel that callers of
// WaitForEvaluation() use to detect that an evaluation was superseded,
// once no keys are being evaluated anymore.
func (rc *RecursiveComputer[TReference, TMetadata]) closeDrainedIfSupersededLocked() {
	if rc.superseded && !rc.drainedClosed && rc.evaluatingKeys.empty() {
		close(rc.drained)
		rc.drainedClosed = true
	}
}

// impureResult is the tag of the graphlet or value of a key of a
// function that is not pure, and the reference of the LookupResult that
// the evaluation obtained from it or wrote to it.
type impureResult struct {
	keyReference object.LocalReference
	tagKeyHash   [sha256.Size]byte
	reference    []byte
}

// recordImpureResult records the reference of the graphlet or value of
// a key of a function that is not pure that the evaluation obtained
// from the cache, or is about to write to it. Deep entries for the
// empty stop set of keys above it list them (see
// verifyImpureResults()).
//
// The evaluation keeps the first reference recorded for every tag,
// including ones validated by hits on deep entries for the empty stop
// set. If another one was recorded before, the values are compared in
// the background, and the evaluation is superseded if they describe
// different outcomes. This happens if multiple keys are requested, one
// of which hits a deep entry for the empty stop set.
func (rc *RecursiveComputer[TReference, TMetadata]) recordImpureResult(ks *KeyState[TReference, TMetadata], tagKeyHash model_tag.DecodableKeyHash, reference TReference, getValue func(ctx context.Context) (model_core.TopLevelMessage[[]byte, TReference], error)) {
	rc.lock.Lock()
	ks.impureResults = append(ks.impureResults, impureResult{
		keyReference: ks.keyReference,
		tagKeyHash:   tagKeyHash.Value,
		reference:    bytes.Clone(reference.GetRawReference()),
	})
	held, ok := rc.impureResults[tagKeyHash.Value]
	if !ok {
		rc.impureResults[tagKeyHash.Value] = reference
	}
	rc.lock.Unlock()
	if ok && !bytes.Equal(held.GetRawReference(), reference.GetRawReference()) {
		rc.compareOutcomesInBackground(ks, tagKeyHash, held, getValue)
	}
}

// verifyImpureResultsConcurrency is the maximum number of tags that
// verifyImpureResults() resolves in parallel.
const verifyImpureResultsConcurrency = 64

// verifyImpureResults is called when a deep entry for the empty stop
// set yields a hit. It checks whether the graphlets and values of keys
// of functions that are not pure that the build that wrote the entry
// used are still the ones that storage keeps, and whether this
// evaluation did not obtain other values for any of them. If so, the
// values are recorded as being used by this evaluation, and true is
// returned.
//
// Deep entries for other stop sets don't need this, as keys of
// functions that are not pure are part of their cuts, meaning that the
// entries are keyed by their values. The cut of the empty stop set only
// consists of the keys for which overrides are present.
func (rc *RecursiveComputer[TReference, TMetadata]) verifyImpureResults(ctx context.Context, results []impureResult) (bool, error) {
	rc.lock.RLock()
	haveImpureResults := rc.haveImpureResultsLocked(results)
	rc.lock.RUnlock()
	if !haveImpureResults {
		return false, nil
	}

	var mismatches atomic.Bool
	keptReferences := make([]TReference, len(results))
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(verifyImpureResultsConcurrency)
	for i, result := range results {
		if mismatches.Load() {
			break
		}
		group.Go(func() error {
			kept, err := rc.tagStore.ResolveTag(groupCtx, result.tagKeyHash)
			if err != nil {
				if status.Code(err) == codes.NotFound {
					mismatches.Store(true)
					return nil
				}
				return err
			}
			if !bytes.Equal(kept.GetRawReference(), result.reference) {
				mismatches.Store(true)
			}
			keptReferences[i] = kept
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return false, util.StatusWrap(err, "Failed to verify values of keys of functions that are not pure")
	}
	if mismatches.Load() {
		return false, nil
	}

	// Record the values atomically, so that values the evaluation
	// obtained in the meantime are taken into account.
	rc.lock.Lock()
	defer rc.lock.Unlock()
	if !rc.haveImpureResultsLocked(results) {
		return false, nil
	}
	for i, result := range results {
		if _, ok := rc.impureResults[result.tagKeyHash]; !ok {
			rc.impureResults[result.tagKeyHash] = keptReferences[i]
		}
	}
	return true, nil
}

// haveImpureResultsLocked returns whether the evaluation did not record
// other references for the tags of a list of graphlets and values of
// keys of functions that are not pure. Keys that the evaluation has
// started evaluating, but whose graphlets and values have not been
// recorded yet (e.g., because a key was computed, but has not been
// uploaded yet), are treated as having other references. This method
// must be called with the RecursiveComputer's lock held, at least for
// reading.
func (rc *RecursiveComputer[TReference, TMetadata]) haveImpureResultsLocked(results []impureResult) bool {
	for _, result := range results {
		if held, ok := rc.impureResults[result.tagKeyHash]; ok && !bytes.Equal(held.GetRawReference(), result.reference) {
			return false
		}
		if ks, ok := rc.keys[result.keyReference]; ok && !slices.ContainsFunc(ks.impureResults, func(recorded impureResult) bool {
			return recorded.tagKeyHash == result.tagKeyHash && bytes.Equal(recorded.reference, result.reference)
		}) {
			return false
		}
	}
	return true
}

// errSuperseded is returned by functions performing an evaluation if
// they stopped, because the evaluation was superseded.
var errSuperseded = errors.New("results of the evaluation were superseded by values written by other builds")

// evaluateRestartingIfSuperseded performs an evaluation by calling
// newRecursiveComputer and run, restarting it if it was superseded by
// other builds (see supersedeLocked()).
//
// Graphlets and values of keys of functions that are not pure are
// written such that storage keeps the value having the lowest
// timestamp. If storage reports that it kept a value written by another
// build instead of one that this evaluation wrote, and both describe
// different outcomes, the evaluation is superseded. Keys that are
// being evaluated complete or are cancelled, after which run is
// expected to return errSuperseded, after uploading the keys that were
// evaluated. Once storage has processed all tags, the evaluation is
// performed again with a new RecursiveComputer, which obtains the
// values that storage kept. Keys that don't depend on superseded
// values are cache hits, and so are the ones derived from the values
// kept by storage if other builds wrote them already. Values that are
// superseded after all requested keys were evaluated don't cause a
// restart, as no work remains to be saved. The evaluation used a single
// outcome for every key either way.
//
// Restarting terminates. An evaluation is only superseded by a value
// having a lower timestamp than the value it wrote. A value that is
// written during a restarted evaluation has a higher timestamp than any
// value that was already present, so it cannot be superseded by one of
// those. Every restart thus replaces values by strictly older ones, and
// the number of values older than the start of a restarted evaluation
// is finite. Timestamps are assigned by the clocks of the builders, so
// which value is older only holds to within the clock skew between
// them. This does not affect termination. If maximumRestarts is not
// zero, the evaluation is restarted at most that many times. The last
// attempt then completes using the values it obtained, even if it is
// superseded.
//
// The RecursiveComputer of the last evaluation, the number of restarts
// and the error returned by run or flushTags are returned.
func evaluateRestartingIfSuperseded[TReference object.BasicReference, TMetadata model_core.ReferenceMetadata](
	ctx context.Context,
	newRecursiveComputer func() (*RecursiveComputer[TReference, TMetadata], error),
	run func(ctx context.Context, rc *RecursiveComputer[TReference, TMetadata]) error,
	flushTags func(ctx context.Context) error,
	maximumRestarts uint32,
) (*RecursiveComputer[TReference, TMetadata], uint32, error) {
	for restarts := uint32(0); ; restarts++ {
		rc, err := newRecursiveComputer()
		if err != nil {
			return nil, restarts, err
		}
		rc.backgroundContext = ctx
		rc.restartsDisabled = maximumRestarts > 0 && restarts >= maximumRestarts
		errRun := run(ctx, rc)

		// Wait for storage to process all tags, so that a
		// restarted evaluation obtains everything that was
		// written, and so that all values that were superseded
		// are reported.
		errFlush := flushTags(ctx)
		rc.background.Wait()
		if !errors.Is(errRun, errSuperseded) {
			if errRun != nil {
				return rc, restarts, errRun
			}
			return rc, restarts, errFlush
		}
		if errFlush != nil {
			return rc, restarts, errFlush
		}
		supersededEvaluationRestartsTotal.Inc()
	}
}
