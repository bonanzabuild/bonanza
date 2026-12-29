//go:build freebsd || linux

package jobserver_test

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"bonanza.build/pkg/jobserver"

	"github.com/stretchr/testify/require"

	"golang.org/x/sys/unix"
)

// action that takes tokens from a jobserver, the way GNU make does.
type action struct {
	t       *testing.T
	fd      int
	release func()
}

func newAction(t *testing.T, pool *jobserver.Pool) *action {
	path := filepath.Join(t.TempDir(), "fifo")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	release, err := pool.AddFIFO(path)
	require.NoError(t, err)
	a := &action{t: t}
	a.release = func() {
		if release != nil {
			release()
			release = nil
		}
	}
	t.Cleanup(a.release)
	fd, err := unix.Open(path, os.O_RDWR|syscall.O_NONBLOCK, 0)
	require.NoError(t, err)
	a.fd = fd
	t.Cleanup(func() { unix.Close(fd) })
	return a
}

func (a *action) tryTake(count int) int {
	n, err := unix.Read(a.fd, make([]byte, count))
	if err == unix.EAGAIN {
		return 0
	}
	require.NoError(a.t, err)
	return n
}

// take waits until exactly the requested number of tokens are obtained.
func (a *action) take(count int) {
	a.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if count -= a.tryTake(count); count == 0 {
			return
		}
		require.True(a.t, time.Now().Before(deadline), "Timed out waiting for %d more tokens", count)
	}
}

// takeAll returns how many tokens can be obtained if they get
// redistributed a couple of times.
func (a *action) takeAll() int {
	count := 0
	for deadline := time.Now().Add(100 * time.Millisecond); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		count += a.tryTake(100)
	}
	return count
}

func (a *action) put(count int) {
	n, err := unix.Write(a.fd, make([]byte, count))
	require.NoError(a.t, err)
	require.Equal(a.t, count, n)
}

func TestPoolFIFO(t *testing.T) {
	newPool := func() *jobserver.Pool {
		return jobserver.NewPool(8, 5*time.Millisecond)
	}

	t.Run("SingleAction", func(t *testing.T) {
		// Actions may run one job without holding a token. All
		// of the others should be available immediately.
		a := newAction(t, newPool())
		require.Equal(t, 7, a.tryTake(100))
		require.Equal(t, 0, a.takeAll())
		a.put(7)
		a.take(7)
	})

	t.Run("IdleActionsDontHoldTokens", func(t *testing.T) {
		pool := newPool()
		a1, a2 := newAction(t, pool), newAction(t, pool)
		// Of the six tokens that remain, one should be kept
		// available for the action that's not using any.
		a1.take(5)
		require.Equal(t, 0, a1.takeAll())
		a2.take(1)
		require.Equal(t, 0, a2.takeAll())
	})

	t.Run("ReclaimFromBusyAction", func(t *testing.T) {
		pool := newPool()
		a1 := newAction(t, pool)
		a1.take(7)

		// There is nothing to give to the second action until
		// the first one completes some of its jobs.
		a2 := newAction(t, pool)
		require.Equal(t, 0, a2.takeAll())

		// Even though the first action keeps on requesting
		// tokens, both should end up having an equal amount.
		held1, held2 := 7, 0
		for deadline := time.Now().Add(10 * time.Second); held1 > 3 || held2 < 3; {
			require.True(t, time.Now().Before(deadline))
			a1.put(1)
			held1--
			// Give the pool the opportunity to respond, just
			// like it takes time to launch a job.
			time.Sleep(time.Millisecond)
			held1 += a1.tryTake(1)
			held2 += a2.tryTake(1)
			require.LessOrEqual(t, held1+held2, 7)
		}
	})

	t.Run("KilledAction", func(t *testing.T) {
		// Tokens that are never returned should become available
		// to others once the action has completed.
		pool := newPool()
		a1 := newAction(t, pool)
		a1.take(7)
		a2 := newAction(t, pool)
		require.Equal(t, 0, a2.takeAll())
		a1.release()
		a2.take(7)
		require.Equal(t, 0, a2.takeAll())
	})

	t.Run("ForgedTokens", func(t *testing.T) {
		// Actions that write tokens they never read should not
		// be able to take tokens from others, or stall them by
		// filling up their own FIFO. As tokens can't be told
		// apart, they can use the ones they were given twice.
		pool := newPool()
		a1, a2 := newAction(t, pool), newAction(t, pool)
		a1.take(3)
		for {
			if _, err := unix.Write(a1.fd, make([]byte, 4096)); err != nil {
				require.Equal(t, unix.EAGAIN, err)
				break
			}
		}
		a2.take(3)
		time.Sleep(100 * time.Millisecond)
		require.LessOrEqual(t, a1.takeAll(), 3)
		a1.release()
		a2.take(4)
		require.Equal(t, 0, a2.takeAll())
	})

	t.Run("MoreActionsThanSlots", func(t *testing.T) {
		pool := newPool()
		var actions []*action
		for range 10 {
			actions = append(actions, newAction(t, pool))
		}
		for _, a := range actions {
			require.Equal(t, 0, a.tryTake(1))
		}
		for _, a := range actions[1:] {
			a.release()
		}
		actions[0].take(7)
	})

	t.Run("NoSlots", func(t *testing.T) {
		// Without slots, every action runs a single job.
		pool := jobserver.NewPool(0, 5*time.Millisecond)
		a1, a2 := newAction(t, pool), newAction(t, pool)
		require.Equal(t, 0, a1.takeAll())
		require.Equal(t, 0, a2.takeAll())
	})

	t.Run("ActionsWithoutFIFO", func(t *testing.T) {
		// Actions that don't obtain tokens still run one job
		// each, leaving fewer tokens for the others.
		pool := newPool()
		release1, release2 := pool.Add(), pool.Add()
		a := newAction(t, pool)
		a.take(5)
		require.Equal(t, 0, a.takeAll())
		release1()
		release2()
		a.take(2)
		require.Equal(t, 0, a.takeAll())
	})

	t.Run("ProtocolClients", func(t *testing.T) {
		// Clients that follow the protocol should together
		// never run more jobs than there are slots, while
		// eventually using all of them.
		pool := newPool()
		actions := []*action{newAction(t, pool), newAction(t, pool), newAction(t, pool)}
		var lock sync.Mutex
		running, peak := len(actions), len(actions)
		var wg sync.WaitGroup
		for _, a := range actions {
			for range 8 {
				wg.Go(func() {
					for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
						var token [1]byte
						if _, err := unix.Read(a.fd, token[:]); err != nil {
							if err != unix.EAGAIN {
								t.Error(err)
								return
							}
							time.Sleep(100 * time.Microsecond)
							continue
						}
						lock.Lock()
						running++
						peak = max(peak, running)
						lock.Unlock()
						time.Sleep(time.Millisecond)
						lock.Lock()
						running--
						lock.Unlock()
						if _, err := unix.Write(a.fd, token[:]); err != nil {
							t.Error(err)
							return
						}
					}
				})
			}
		}
		wg.Wait()
		require.Equal(t, 8, peak)
	})

	t.Run("MissingFIFO", func(t *testing.T) {
		_, err := newPool().AddFIFO(filepath.Join(t.TempDir(), "fifo"))
		require.Error(t, err)
	})
}
