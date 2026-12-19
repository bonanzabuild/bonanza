package evaluation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"slices"
	"sync"
	"sync/atomic"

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
			Help:      "Number of graphlets and values of keys of functions that are not pure that were written to the cache, partitioned by whether storage kept a value having the same reference, a different value that another build wrote first, or an entry of another kind, which results cannot replace, or rejected the value.",
		},
		[]string{"outcome"},
	)
	impureResultsSameReference      = impureResultsTotal.WithLabelValues("same_reference")
	impureResultsDifferentReference = impureResultsTotal.WithLabelValues("different_reference")
	impureResultsDifferentKind      = impureResultsTotal.WithLabelValues("different_kind")
	impureResultsRejected           = impureResultsTotal.WithLabelValues("rejected")
)

func registerImpureResultsMetrics() {
	impureResultsPrometheusMetrics.Do(func() {
		prometheus.MustRegister(impureResultsTotal)
	})
}

// receiveImpureResult is called when storage has processed the write
// of a graphlet or value of a key of a function that is not pure,
// providing the reference of the value that storage kept. If it
// differs from the one that was written, another build wrote a
// different value first. That build and subsequent builds obtain the
// other value, while this build continues to use its own.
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
func (rc *RecursiveComputer[TReference, TMetadata]) receiveImpureResult(ks *KeyState[TReference, TMetadata], written, kept TReference, keptIsResult bool, err error) {
	lost := true
	if err != nil {
		impureResultsRejected.Inc()
	} else if bytes.Equal(written.GetRawReference(), kept.GetRawReference()) {
		impureResultsSameReference.Inc()
		lost = false
	} else if keptIsResult {
		impureResultsDifferentReference.Inc()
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
// set.
func (rc *RecursiveComputer[TReference, TMetadata]) recordImpureResult(ks *KeyState[TReference, TMetadata], tagKeyHash [sha256.Size]byte, reference TReference) {
	rc.lock.Lock()
	defer rc.lock.Unlock()
	ks.impureResults = append(ks.impureResults, impureResult{
		keyReference: ks.keyReference,
		tagKeyHash:   tagKeyHash,
		reference:    bytes.Clone(reference.GetRawReference()),
	})
	if _, ok := rc.impureResults[tagKeyHash]; !ok {
		rc.impureResults[tagKeyHash] = reference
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
