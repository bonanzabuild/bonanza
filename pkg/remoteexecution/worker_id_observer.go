package remoteexecution

import (
	"context"
)

// WorkerIDObserver is called by clients created by NewRemoteClient
// when the scheduler reports that an action is executing on a worker
// that differs from the one that was reported previously.
type WorkerIDObserver func(workerID map[string]string)

type workerIDObserverKey struct{}

// ContextWithWorkerIDObserver returns a context that causes clients
// created by NewRemoteClient to report the ID of the worker executing
// the action to the provided observer.
//
// This is provided through the context, so that callers can observe
// the worker without requiring all clients that wrap the remote
// client to forward this information.
func ContextWithWorkerIDObserver(ctx context.Context, observer WorkerIDObserver) context.Context {
	return context.WithValue(ctx, workerIDObserverKey{}, observer)
}

func getWorkerIDObserver(ctx context.Context) WorkerIDObserver {
	if observer, ok := ctx.Value(workerIDObserverKey{}).(WorkerIDObserver); ok {
		return observer
	}
	return func(map[string]string) {}
}
