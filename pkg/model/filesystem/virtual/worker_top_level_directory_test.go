package virtual_test

import (
	"context"
	"sync"
	"testing"

	model_filesystem_virtual "bonanza.build/pkg/model/filesystem/virtual"

	"github.com/buildbarn/bb-remote-execution/pkg/filesystem/virtual"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"github.com/stretchr/testify/require"
)

// fakeDirectoryHandle records the names for which removal notifications
// were sent, together with whether a concurrent AddChild() call had
// already returned at that point.
type fakeDirectoryHandle struct {
	virtual.StatefulHandleAllocation
	virtual.StatefulDirectoryHandle

	lock          sync.Mutex
	notifications []string
	addReturned   bool
}

func (h *fakeDirectoryHandle) AsStatefulDirectory(directory virtual.Directory) virtual.StatefulDirectoryHandle {
	return h
}

func (h *fakeDirectoryHandle) NotifyRemoval(name path.Component) {
	h.lock.Lock()
	defer h.lock.Unlock()
	if h.addReturned {
		h.notifications = append(h.notifications, name.String()+" after add returned")
	} else {
		h.notifications = append(h.notifications, name.String())
	}
}

func (h *fakeDirectoryHandle) setAddReturned() {
	h.lock.Lock()
	h.addReturned = true
	h.lock.Unlock()
}

func (h *fakeDirectoryHandle) getNotifications() []string {
	h.lock.Lock()
	defer h.lock.Unlock()
	return append([]string(nil), h.notifications...)
}

func TestWorkerTopLevelDirectory(t *testing.T) {
	ctx := context.Background()
	name := path.MustNewComponent("c6add83b-eeae-4755-9dde-68ad80fed342")

	t.Run("AddChildInvalidates", func(t *testing.T) {
		// Adding a child must discard anything the kernel has
		// cached for the name, including negative entries.
		h := &fakeDirectoryHandle{}
		d := model_filesystem_virtual.NewWorkerTopLevelDirectory(h)
		require.NoError(t, d.AddChild(ctx, name, virtual.DirectoryChild{}))
		require.Equal(t, []string{name.String()}, h.getNotifications())
	})

	t.Run("RemoveChildInvalidatesBeforeReuse", func(t *testing.T) {
		// When an action waits to reuse a stable name, the
		// entry of the previous directory must be invalidated
		// before the waiting AddChild() returns. Otherwise the
		// next action may see the previous directory's contents.
		h := &fakeDirectoryHandle{}
		d := model_filesystem_virtual.NewWorkerTopLevelDirectory(h)
		require.NoError(t, d.AddChild(ctx, name, virtual.DirectoryChild{}))

		added := make(chan error, 1)
		go func() {
			err := d.AddChild(ctx, name, virtual.DirectoryChild{})
			h.setAddReturned()
			added <- err
		}()

		d.RemoveChild(name)
		require.NoError(t, <-added)

		notifications := h.getNotifications()
		require.Len(t, notifications, 3)
		require.Equal(t, name.String(), notifications[0], "AddChild")
		require.Equal(t, name.String(), notifications[1], "RemoveChild must notify before the waiting AddChild returns")
	})
}
