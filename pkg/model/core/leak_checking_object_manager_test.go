package core_test

import (
	"testing"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/storage/object"

	"github.com/stretchr/testify/require"
)

// discardingObjectManager is an ObjectManager that does not store any
// objects. It is used as the base of LeakCheckingObjectManager.
type discardingObjectManager struct {
	model_core.ObjectCapturer[object.LocalReference, model_core.NoopReferenceMetadata]
}

func (discardingObjectManager) ReferenceObject(entry model_core.MetadataEntry[model_core.NoopReferenceMetadata]) object.LocalReference {
	return entry.LocalReference
}

func TestLeakCheckingObjectManager(t *testing.T) {
	baseObjectManager := discardingObjectManager{
		ObjectCapturer: model_core.NewDiscardingObjectCapturer[object.LocalReference](),
	}

	t.Run("WithStackTraces", func(t *testing.T) {
		// Leaks should be reported together with the stack
		// trace at which the leaked metadata was created.
		objectManager := model_core.NewLeakCheckingObjectManager[object.LocalReference, model_core.NoopReferenceMetadata](baseObjectManager, true)
		objectManager.CaptureExistingObject(object.LocalReference{}).Discard()
		objectManager.CaptureExistingObject(object.LocalReference{})

		require.Equal(t, 1, objectManager.GetCurrentValidMetadataCount())
		leaks := objectManager.FormatLeaks()
		require.Regexp(t, "^1 metadata values created at:\n", leaks)
		require.Contains(t, leaks, "core_test.TestLeakCheckingObjectManager.func")
		require.Contains(t, leaks, "leak_checking_object_manager_test.go:")
	})

	t.Run("WithoutStackTraces", func(t *testing.T) {
		// Leaks should still be detected. As no stack traces
		// are captured, all of them are reported as a single
		// group.
		objectManager := model_core.NewLeakCheckingObjectManager[object.LocalReference, model_core.NoopReferenceMetadata](baseObjectManager, false)
		objectManager.CaptureExistingObject(object.LocalReference{}).Discard()
		objectManager.CaptureExistingObject(object.LocalReference{})
		objectManager.CaptureExistingObject(object.LocalReference{})

		require.Equal(t, 2, objectManager.GetCurrentValidMetadataCount())
		require.Equal(t, "2 metadata values created at locations that were not captured\n", objectManager.FormatLeaks())
	})
}
