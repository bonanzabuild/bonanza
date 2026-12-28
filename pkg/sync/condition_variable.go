package sync

import (
	"context"
	"sync"

	"github.com/buildbarn/bb-storage/pkg/util"
)

// ConditionVariable implements a condition variable, similar to
// sync.Cond. The difference is that its Wait() operation takes a
// context, allowing the waiting to be interrupted.
//
// Like sync.Cond, Signal() and Broadcast() should be called while
// holding the lock that waiters pass to Wait(), after changing the
// state they wait on. This ensures that no wake-ups are lost.
//
// The zero value is ready to use.
type ConditionVariable struct {
	// Protects the list of waiters. It is held for a short amount
	// of time only, and is needed because waiters whose context is
	// cancelled remove themselves without holding the caller's
	// lock.
	lock sync.Mutex
	head *conditionVariableWaiter
	tail *conditionVariableWaiter
}

type conditionVariableWaiter struct {
	previous *conditionVariableWaiter
	next     *conditionVariableWaiter
	wakeup   chan struct{}

	// Whether the waiter is still in the list of waiters. Once
	// removed by Signal() or Broadcast(), wakeup is closed.
	queued bool
	// Whether the waiter was removed by Signal(), meaning it is
	// responsible for passing on the wake-up if it ends up not
	// acting on it.
	signaled bool
}

func (c *ConditionVariable) pushBackLocked(w *conditionVariableWaiter) {
	w.previous = c.tail
	if c.tail == nil {
		c.head = w
	} else {
		c.tail.next = w
	}
	c.tail = w
	w.queued = true
}

func (c *ConditionVariable) removeLocked(w *conditionVariableWaiter) {
	if w.previous == nil {
		c.head = w.next
	} else {
		w.previous.next = w.next
	}
	if w.next == nil {
		c.tail = w.previous
	} else {
		w.next.previous = w.previous
	}
	w.previous = nil
	w.next = nil
	w.queued = false
}

// Signal on the condition variable, waking up the goroutine that has
// been waiting the longest, if any.
//
// Only use this method if any single waiter is capable of acting on
// the change in state that was made, and doing so is all that is
// needed. If the woken up goroutine has its context cancelled before
// it reacquires the lock, the wake-up is passed on to the next waiter.
func (c *ConditionVariable) Signal() {
	c.lock.Lock()
	if w := c.head; w != nil {
		c.removeLocked(w)
		w.signaled = true
		close(w.wakeup)
	}
	c.lock.Unlock()
}

// Broadcast on the condition variable, waking up any goroutines that
// are waiting.
func (c *ConditionVariable) Broadcast() {
	c.lock.Lock()
	for w := c.head; w != nil; w = c.head {
		c.removeLocked(w)
		close(w.wakeup)
	}
	c.lock.Unlock()
}

// Wait for a signal or broadcast to occur on the condition variable.
// Upon success, the provided lock will be reacquired. Upon failure, the
// lock will be left unlocked.
func (c *ConditionVariable) Wait(ctx context.Context, l sync.Locker) error {
	w := &conditionVariableWaiter{
		wakeup: make(chan struct{}),
	}
	c.lock.Lock()
	c.pushBackLocked(w)
	c.lock.Unlock()

	l.Unlock()
	select {
	case <-w.wakeup:
		l.Lock()
		return nil
	case <-ctx.Done():
		c.lock.Lock()
		if w.queued {
			c.removeLocked(w)
			c.lock.Unlock()
		} else {
			// We got woken up concurrently with the context
			// being cancelled. If this was due to Signal(),
			// some other waiter may need to act on it instead.
			signaled := w.signaled
			c.lock.Unlock()
			if signaled {
				c.Signal()
			}
		}
		return util.StatusFromContext(ctx)
	}
}
