package evaluation

import (
	"bonanza.build/pkg/storage/object"

	"github.com/prometheus/client_golang/prometheus"

	dto "github.com/prometheus/client_model/go"
)

// SetCoverDeepEntriesForTesting controls whether deep entries refer to
// the deep entries of keys below them. Tests disable it to show what
// happens without it. The previous value is returned.
func SetCoverDeepEntriesForTesting(cover bool) bool {
	previous := coverDeepEntries
	coverDeepEntries = cover
	return previous
}

// SetDeepEntryUploadHooksForTesting sets functions that are called
// after the deep entries of a key are written, before keys above it can
// observe that, and when a walk of a cut needs to wait for a key below
// to be uploaded. Passing nil removes them.
func SetDeepEntryUploadHooksForTesting(beforeUploaded, cutPending func(keyReference object.LocalReference)) {
	beforeDeepEntriesUploadedHook = beforeUploaded
	cutPendingHook = cutPending
}

// DeepEntryLookupsForTesting returns the number of lookups of deep
// entries with a given outcome, summed over all tiers and stop sets.
func DeepEntryLookupsForTesting(outcome string) float64 {
	return sumCounterVecForTesting(deepEntryLookupsTotal, "outcome", outcome)
}

// DeepEntryWritesForTesting returns the value of the counter of deep
// entry writes of a given kind, summed over all tiers and stop sets.
func DeepEntryWritesForTesting(kind string) float64 {
	return sumCounterVecForTesting(deepEntryWritesTotal, "kind", kind)
}

func sumCounterVecForTesting(counterVec *prometheus.CounterVec, labelName, labelValue string) float64 {
	metrics := make(chan prometheus.Metric)
	go func() {
		counterVec.Collect(metrics)
		close(metrics)
	}()
	total := 0.0
	for metric := range metrics {
		var m dto.Metric
		if err := metric.Write(&m); err != nil {
			panic(err)
		}
		for _, label := range m.GetLabel() {
			if label.GetName() == labelName && label.GetValue() == labelValue {
				total += m.GetCounter().GetValue()
			}
		}
	}
	return total
}
