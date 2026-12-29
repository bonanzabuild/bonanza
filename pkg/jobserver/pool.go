// Package jobserver implements the server side of the GNU make jobserver
// protocol, allowing actions to coordinate how many jobs they run in
// parallel.
package jobserver

import (
	"math"
	"slices"
	"sync"
	"time"
)

// pipe is a FIFO through which a single action obtains tokens. Actions
// take a token by reading a byte, and return it by writing it back.
//
// Unread(), TryTake() and Put() are called with the lock of the pool
// held. The function provided to WaitReadable() acquires it. Close() is
// called without holding it, as it waits for WaitReadable() to return.
type pipe interface {
	// Unread returns the number of tokens that are in the pipe,
	// meaning that the action is not using them.
	Unread() (int, error)
	// TryTake removes up to len(buffer) tokens from the pipe,
	// without waiting for the action to return any.
	TryTake(buffer []byte) (int, error)
	// Put adds up to len(tokens) tokens to the pipe, without
	// waiting for there to be space.
	Put(tokens []byte) (int, error)
	// WaitReadable calls a function every time the pipe may have
	// become readable, until it returns true. It returns an error
	// if the pipe is closed, or if waiting is not supported.
	WaitReadable(f func() bool) error
	Close() error
}

// member is an action that obtains tokens from the pool through a pipe.
type member struct {
	pipe pipe
	// Number of tokens that were put into the pipe, minus the ones
	// that were taken out again by the pool.
	given int
	// Number of tokens the action can put to use. Actions that have
	// tokens left in their pipe don't benefit from getting many more
	// of them.
	demand int
	// Number of tokens that the action should have.
	target int
	// Whether a goroutine is waiting for the action to return tokens.
	reclaiming bool
	// Whether the pipe does not support waiting for it to become
	// readable, meaning that tokens can only be reclaimed by
	// rebalance().
	cannotWait bool
	// Whether the action has completed.
	removed bool
}

// Pool of job slots that is shared by all actions that run on a worker.
//
// Every action has its own pipe. If they were to share one, tokens that
// are held by actions that crash or get killed would be lost. It would
// also permit actions to interfere with each other. The downside is that
// tokens need to be moved between pipes, depending on which actions are
// able to use them.
type Pool struct {
	slots    int
	interval time.Duration
	// Tokens to write into pipes.
	tokens []byte

	lock sync.Mutex
	// Number of actions that are running, regardless of whether they
	// obtain tokens. Each of them runs at least one job.
	running int
	members []*member
	// Whether a goroutine is redistributing tokens periodically.
	ticking bool
	// Scratch space for rebalance() and reading from pipes.
	order  []*member
	buffer []byte
}

// NewPool creates a pool that attempts to let actions run no more than
// a given number of jobs at a time. While multiple actions obtain
// tokens, they are redistributed at the provided interval.
func NewPool(slots int, interval time.Duration) *Pool {
	tokens := make([]byte, slots)
	for i := range tokens {
		tokens[i] = '+'
	}
	return &Pool{
		slots:    slots,
		interval: interval,
		tokens:   tokens,
		buffer:   make([]byte, max(slots, 1)),
	}
}

// Add an action that does not obtain tokens to the pool. As it runs a
// job, fewer tokens are available to others. The function that is
// returned must be called exactly once, when the action completes.
func (p *Pool) Add() func() {
	p.lock.Lock()
	p.running++
	p.rebalance()
	p.lock.Unlock()
	return p.remove
}

func (p *Pool) remove() {
	p.lock.Lock()
	p.running--
	p.rebalance()
	p.lock.Unlock()
}

// addPipe adds an action that obtains tokens through a pipe. The
// function that is returned must be called exactly once, when the
// action has completed. Any tokens it still holds at that point become
// available to others.
func (p *Pool) addPipe(pipe pipe) func() {
	m := &member{pipe: pipe}
	p.lock.Lock()
	p.running++
	p.members = append(p.members, m)
	if len(p.members) >= 2 && !p.ticking {
		p.ticking = true
		go p.tick()
	}
	p.rebalance()
	p.lock.Unlock()

	return func() {
		p.lock.Lock()
		p.running--
		m.removed = true
		i := slices.Index(p.members, m)
		p.members = slices.Delete(p.members, i, i+1)

		// Take any tokens out of the pipe, as processes of the
		// action may outlive it. Tokens they hold are lost to
		// them, as the pool forgets about them.
		p.tryTake(m, math.MaxInt)
		m.given = 0

		p.rebalance()
		p.lock.Unlock()
		pipe.Close()
	}
}

// tick redistributes tokens while multiple actions obtain them. With a
// single action, there is nothing to redistribute.
func (p *Pool) tick() {
	ticker := time.NewTicker(p.interval)
	defer ticker.Stop()
	for range ticker.C {
		p.lock.Lock()
		if len(p.members) < 2 {
			p.ticking = false
			p.lock.Unlock()
			return
		}
		p.rebalance()
		p.lock.Unlock()
	}
}

// tryTake removes up to a given number of tokens from the pipe of an
// action, without adjusting the number of tokens it has been given.
func (p *Pool) tryTake(m *member, count int) int {
	taken := 0
	for taken < count {
		n, err := m.pipe.TryTake(p.buffer[:min(count-taken, len(p.buffer))])
		if err != nil || n == 0 {
			break
		}
		taken += n
	}
	return taken
}

// rebalance moves tokens to the actions that are able to use them.
//
// Errors on pipes are ignored. They only cause actions to run with less
// parallelism, which is not a reason to let them fail.
func (p *Pool) rebalance() {
	for _, m := range p.members {
		unread, err := m.pipe.Unread()
		if err != nil {
			unread = 0
		}
		if excess := unread - m.given; excess > 0 {
			// The action wrote more tokens than it read.
			// Take them out, so that the action can't use
			// more tokens than it was given.
			unread -= p.tryTake(m, excess)
		}
		m.demand = math.MaxInt
		if unread > 0 {
			// Keep one token available, so that we can tell
			// when the action needs more of them.
			m.demand = m.given - unread + 1
		}
	}

	// Every action may run a single job without obtaining a token.
	spare := max(p.slots-p.running, 0)
	p.order = append(p.order[:0], p.members...)
	allocate(spare, p.order)
	clear(p.order)

	available := spare
	for _, m := range p.members {
		if surplus := m.given - m.target; surplus > 0 {
			m.given -= p.tryTake(m, surplus)
			if m.given > m.target && !m.reclaiming && !m.cannotWait {
				m.reclaiming = true
				go p.reclaim(m)
			}
		}
		available -= m.given
	}
	for _, m := range p.members {
		if count := min(m.target-m.given, available); count > 0 {
			if put, err := m.pipe.Put(p.tokens[:count]); err == nil {
				m.given += put
				available -= put
			}
		}
	}
}

// reclaim takes tokens from an action that has too many of them, as
// soon as it returns them. If we were to only do this periodically, the
// action would always be able to use them again before we get to it.
func (p *Pool) reclaim(m *member) {
	if m.pipe.WaitReadable(func() bool {
		p.lock.Lock()
		defer p.lock.Unlock()
		if m.removed {
			return true
		}
		if surplus := m.given - m.target; surplus > 0 {
			if taken := p.tryTake(m, surplus); taken > 0 {
				m.given -= taken
				p.rebalance()
			}
		}
		if m.given > m.target {
			return false
		}
		m.reclaiming = false
		return true
	}) != nil {
		// The action completed, or waiting is not supported.
		// In the latter case, leave reclaiming tokens to
		// rebalance().
		p.lock.Lock()
		m.reclaiming = false
		m.cannotWait = !m.removed
		p.lock.Unlock()
	}
}
