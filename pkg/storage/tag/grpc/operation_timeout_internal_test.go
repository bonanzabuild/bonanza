package grpc

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRoundUpOperationTimeout(t *testing.T) {
	t.Run("Expired", func(t *testing.T) {
		require.Equal(t, time.Duration(0), roundUpOperationTimeout(0))
		require.Equal(t, time.Duration(0), roundUpOperationTimeout(-1500*time.Millisecond))
	})

	t.Run("Exact", func(t *testing.T) {
		require.Equal(t, time.Second, roundUpOperationTimeout(time.Second))
		require.Equal(t, 30*time.Second, roundUpOperationTimeout(30*time.Second))
	})

	t.Run("RoundedUp", func(t *testing.T) {
		// Timeouts must never be shortened, as that would
		// cause the server to give up on operations before
		// their callers do.
		require.Equal(t, time.Second, roundUpOperationTimeout(time.Nanosecond))
		require.Equal(t, 2*time.Second, roundUpOperationTimeout(time.Second+time.Nanosecond))
		require.Equal(t, 30*time.Second, roundUpOperationTimeout(29*time.Second+999999999*time.Nanosecond))
	})

	t.Run("Overflow", func(t *testing.T) {
		// Rounding up the largest durations would overflow.
		// These are effectively infinite, so rounding down
		// doesn't shorten them noticeably.
		rounded := roundUpOperationTimeout(math.MaxInt64)
		require.Positive(t, rounded)
		require.Zero(t, rounded%operationTimeoutGranularity)
	})
}
