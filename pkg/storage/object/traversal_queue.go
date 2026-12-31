package object

import (
	"container/heap"
	"context"
	"sync"

	"bonanza.build/pkg/ds"
	pg_sync "bonanza.build/pkg/sync"
)

// TraversableObject is a constraint for the types of objects that can
// be placed in TraversalQueue.
type TraversableObject interface {
	GetLocalReference() LocalReference
}

// TraversalQueue is a queue of objects that still need to be processed
// as part of the traversal of one or more graphs of objects. It places
// a limit on the number and total size of parent objects that have been
// dequeued, but whose processing has not been completed. This bounds
// the amount of memory that is used by the traversal.
//
// Objects are dequeued in order of increasing height, so that objects
// lower in the graph are given precedence. This ensures that the limit
// can't be exhausted by objects higher up in the graph.
//
// TraversalQueue performs no locking of its own. Callers must hold a
// lock while calling any of its methods.
type TraversalQueue[T TraversableObject] struct {
	remainingParentsLimit Limit
	pendingObjects        pendingObjectsHeap[T]
	wakeup                pg_sync.ConditionVariable
}

// NewTraversalQueue creates a TraversalQueue that is initially empty.
func NewTraversalQueue[T TraversableObject](parentsLimit Limit) TraversalQueue[T] {
	return TraversalQueue[T]{
		remainingParentsLimit: parentsLimit,
	}
}

// Enqueue an object, so that it may be returned by TryDequeue().
func (q *TraversalQueue[T]) Enqueue(o T) {
	heap.Push(&q.pendingObjects, o)
	q.Wakeup()
}

// TryDequeue returns the next object to process, if any.
//
// Dequeueing an object not only acquires the capacity needed to process
// the object itself, but also that of all parents along any path
// underneath it. Otherwise we may dequeue too many objects stored at
// the top of the graph, preventing us from processing lower ones
// without exceeding the limit. ReleaseChildren() needs to be called
// after the object's children have been enqueued, while ReleaseParent()
// needs to be called once the object has been processed completely.
func (q *TraversalQueue[T]) TryDequeue() (T, bool) {
	if q.pendingObjects.Len() > 0 && q.remainingParentsLimit.AcquireParentAndChildren(q.pendingObjects.Slice[0].GetLocalReference()) {
		return heap.Pop(&q.pendingObjects).(T), true
	}
	var none T
	return none, false
}

// ReleaseChildren releases the capacity that was acquired by
// TryDequeue() for processing the children of an object.
func (q *TraversalQueue[T]) ReleaseChildren(reference LocalReference) {
	q.remainingParentsLimit.ReleaseChildren(reference)
	q.Wakeup()
}

// ReleaseParent releases the capacity that was acquired by TryDequeue()
// for processing the object itself.
func (q *TraversalQueue[T]) ReleaseParent(reference LocalReference) {
	q.remainingParentsLimit.ReleaseParent(reference)
	q.Wakeup()
}

// Wait until it is worth calling TryDequeue() again. Upon success, the
// provided lock will be reacquired. Upon failure, the lock will be left
// unlocked.
func (q *TraversalQueue[T]) Wait(ctx context.Context, l sync.Locker) error {
	return q.wakeup.Wait(ctx, l)
}

// Wakeup causes any pending calls to Wait() to return.
func (q *TraversalQueue[T]) Wakeup() {
	q.wakeup.Broadcast()
}

// pendingObjectsHeap is a binary heap of objects that still need to be
// processed.
type pendingObjectsHeap[T TraversableObject] struct {
	ds.Slice[T]
}

func (h pendingObjectsHeap[T]) Less(i, j int) bool {
	return h.Slice[i].GetLocalReference().CompareByHeight(h.Slice[j].GetLocalReference()) < 0
}
