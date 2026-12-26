package sync

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (c *ConditionVariable) getWaitersCount() int {
	c.lock.Lock()
	defer c.lock.Unlock()
	n := 0
	for w := c.head; w != nil; w = w.next {
		n++
	}
	return n
}

// waitForWaiters blocks until a given number of goroutines are blocked
// in ConditionVariable.Wait().
func waitForWaiters(t testing.TB, c *ConditionVariable, n int) {
	for c.getWaitersCount() != n {
		time.Sleep(time.Millisecond)
	}
}

// startWaiters launches goroutines that each wait on the condition
// variable once, and report their index once woken up.
func startWaiters(ctx context.Context, t *testing.T, c *ConditionVariable, l *sync.Mutex, n int) <-chan int {
	woken := make(chan int, n)
	initialWaiters := c.getWaitersCount()
	for i := 0; i < n; i++ {
		l.Lock()
		go func() {
			if err := c.Wait(ctx, l); err == nil {
				l.Unlock()
				woken <- i
			}
		}()
		// Waiting for the goroutine to register itself ensures
		// that waiters are queued in index order.
		waitForWaiters(t, c, initialWaiters+i+1)
	}
	return woken
}

func requireNotWoken(t *testing.T, woken <-chan int) {
	select {
	case i := <-woken:
		t.Fatalf("Waiter %d was woken up unexpectedly", i)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestConditionVariable(t *testing.T) {
	t.Run("SignalWithoutWaiters", func(t *testing.T) {
		// Signals are not remembered. A subsequent call to
		// Wait() blocks until the next signal.
		var c ConditionVariable
		var l sync.Mutex
		c.Signal()
		c.Broadcast()
		woken := startWaiters(context.Background(), t, &c, &l, 1)
		requireNotWoken(t, woken)

		l.Lock()
		c.Signal()
		l.Unlock()
		require.Equal(t, 0, <-woken)
	})

	t.Run("SignalWakesOneInOrder", func(t *testing.T) {
		var c ConditionVariable
		var l sync.Mutex
		woken := startWaiters(context.Background(), t, &c, &l, 3)

		for i := 0; i < 3; i++ {
			l.Lock()
			c.Signal()
			l.Unlock()
			require.Equal(t, i, <-woken)
			requireNotWoken(t, woken)
			require.Equal(t, 2-i, c.getWaitersCount())
		}
	})

	t.Run("BroadcastWakesAll", func(t *testing.T) {
		var c ConditionVariable
		var l sync.Mutex
		woken := startWaiters(context.Background(), t, &c, &l, 5)

		l.Lock()
		c.Broadcast()
		l.Unlock()
		seen := map[int]struct{}{}
		for len(seen) < 5 {
			seen[<-woken] = struct{}{}
		}
		require.Equal(t, 0, c.getWaitersCount())
	})

	t.Run("ContextCancellation", func(t *testing.T) {
		var c ConditionVariable
		var l sync.Mutex
		woken := startWaiters(context.Background(), t, &c, &l, 1)

		ctx, cancel := context.WithCancel(context.Background())
		errs := make(chan error, 1)
		l.Lock()
		go func() { errs <- c.Wait(ctx, &l) }()
		waitForWaiters(t, &c, 2)
		cancel()
		requireCanceled(t, <-errs)

		// The cancelled waiter must have removed itself and
		// left the lock unlocked, so that a subsequent signal
		// goes to the remaining waiter.
		require.Equal(t, 1, c.getWaitersCount())
		l.Lock()
		c.Signal()
		l.Unlock()
		require.Equal(t, 0, <-woken)
	})

	t.Run("SignalBetweenUnlockAndSelect", func(t *testing.T) {
		// Signal() may be called after Wait() has released the
		// lock, but before it starts blocking. This must not
		// cause the wake-up to be lost.
		var c ConditionVariable
		l := &signalingLocker{c: &c}
		l.Lock()
		require.NoError(t, c.Wait(context.Background(), l))
		l.Unlock()
	})

	t.Run("SignalPassedOnUponCancellation", func(t *testing.T) {
		// If a waiter is signaled while its context is being
		// cancelled, it may observe the cancellation. The
		// signal must then be passed on to another waiter, so
		// that it is not lost.
		for iteration := 0; iteration < 100; iteration++ {
			var c ConditionVariable
			var l sync.Mutex
			woken := startWaiters(context.Background(), t, &c, &l, 1)

			ctx, cancel := context.WithCancel(context.Background())
			errs := make(chan error, 1)
			l.Lock()
			go func() {
				err := c.Wait(ctx, &l)
				if err == nil {
					l.Unlock()
				}
				errs <- err
			}()
			waitForWaiters(t, &c, 2)

			// Move the cancellable waiter to the front.
			l.Lock()
			c.Signal()
			l.Unlock()
			require.Equal(t, 0, <-woken)
			woken = startWaiters(context.Background(), t, &c, &l, 1)

			l.Lock()
			c.Signal()
			cancel()
			l.Unlock()
			if err := <-errs; err == nil {
				// The signal was consumed by the
				// cancellable waiter.
				requireNotWoken(t, woken)
				l.Lock()
				c.Signal()
				l.Unlock()
			}
			require.Equal(t, 0, <-woken)
		}
	})
}

func requireCanceled(t *testing.T, err error) {
	require.Equal(t, codes.Canceled, status.Code(err))
}

// signalingLocker is a sync.Locker that signals the condition variable
// right after being unlocked.
type signalingLocker struct {
	sync.Mutex
	c *ConditionVariable
}

func (l *signalingLocker) Unlock() {
	l.Mutex.Unlock()
	l.c.Signal()
}

// benchmarkIdleConsumers models a pool of consumers that wait for
// items on a condition variable, like the goroutines calling
// RecursiveComputer.ProcessNextUploadableKey(). Items are produced one
// at a time, each waking up consumers either through Signal() or
// Broadcast(). It reports the number of times a consumer returned from
// Wait() per item.
func benchmarkIdleConsumers(b *testing.B, consumers int, wake func(c *ConditionVariable)) {
	var c ConditionVariable
	var l sync.RWMutex
	pending := 0
	done := false
	var wakeups atomic.Int64
	itemConsumed := make(chan struct{}, 1)

	var wg sync.WaitGroup
	for i := 0; i < consumers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Lock()
			for {
				for pending == 0 && !done {
					if err := c.Wait(context.Background(), &l); err != nil {
						panic(err)
					}
					wakeups.Add(1)
				}
				if pending == 0 {
					l.Unlock()
					return
				}
				pending--
				l.Unlock()
				itemConsumed <- struct{}{}
				l.Lock()
			}
		}()
	}
	waitForWaiters(b, &c, consumers)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		l.Lock()
		pending++
		wake(&c)
		l.Unlock()
		<-itemConsumed
	}
	b.StopTimer()

	l.Lock()
	done = true
	c.Broadcast()
	l.Unlock()
	wg.Wait()
	b.ReportMetric(float64(wakeups.Load())/float64(b.N), "wakeups/op")
}

func BenchmarkConditionVariableIdleConsumers(b *testing.B) {
	for _, consumers := range []int{8, 64, 512} {
		b.Run(fmt.Sprintf("Consumers%d", consumers), func(b *testing.B) {
			b.Run("Broadcast", func(b *testing.B) {
				benchmarkIdleConsumers(b, consumers, (*ConditionVariable).Broadcast)
			})
			b.Run("Signal", func(b *testing.B) {
				benchmarkIdleConsumers(b, consumers, (*ConditionVariable).Signal)
			})
		})
	}
}
