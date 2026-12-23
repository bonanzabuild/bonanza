package core

import (
	"context"
	"sync"

	"bonanza.build/pkg/encoding/protorecord"
	model_encoding "bonanza.build/pkg/model/encoding"
	"bonanza.build/pkg/proto/encoding/protorecord/messagetype"
	"bonanza.build/pkg/storage/object"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	messageObjectCreatorPrometheusMetrics sync.Once

	// Buckets for sizes of objects, up to the maximum size of an
	// object.
	messageObjectCreatorSizeBytesBuckets = prometheus.ExponentialBuckets(1<<6, 2, 16)

	messageObjectCreatorObjectsCreatedSizeBytes = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "bonanza",
			Subsystem: "message_object_creator",
			Name:      "objects_created_size_bytes",
			Help:      "Size of objects that were created, in bytes, by type of message. Objects that are recreated to upload them are included every time.",
			Buckets:   messageObjectCreatorSizeBytesBuckets,
		},
		[]string{"type"},
	)
	messageObjectCreatorObjectsWrittenSizeBytes = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: "bonanza",
			Subsystem: "message_object_creator",
			Name:      "objects_written_size_bytes",
			Help:      "Size of created objects that were written to storage, because storage did not have them yet, in bytes, by type of message. This may include objects of which storage only requested the outgoing references.",
			Buckets:   messageObjectCreatorSizeBytesBuckets,
		},
		[]string{"type"},
	)
)

// DeterministicMessageObjectCreator creates objects containing messages
// of a given type, encoding them deterministically. It is the
// counterpart of MessageObjectReader: a creator is constructed once for
// a given message type and encoder, after which it can be used to
// create any number of objects.
//
// TMetadata only determines the signatures of the creator's methods.
// Creators can thus be converted to creators for other types of
// metadata (e.g., DeterministicMessageObjectCreator[TOther, TView](c)),
// which allows them to be stored in places that are not specific to a
// type of metadata.
//
// The creator records the sizes of the objects it creates in Prometheus
// metrics, labeled with the name of the message type (e.g.,
// "bonanza.model.command.Action"). It does the same for objects that are
// reported as being written to storage through the CreatedObjectMonitor
// that they carry.
type DeterministicMessageObjectCreator[TMetadata ReferenceMetadata, TView any] struct {
	common  messageObjectCreator
	encoder model_encoding.DeterministicBinaryEncoder
}

// NewDeterministicMessageObjectCreator creates a
// DeterministicMessageObjectCreator for messages of type TView, which
// uses the provided encoder.
func NewDeterministicMessageObjectCreator[
	TMetadata ReferenceMetadata,
	TView messagetype.TemplateArgument[TView],
](
	referenceFormat object.ReferenceFormat,
	encoder model_encoding.DeterministicBinaryEncoder,
) DeterministicMessageObjectCreator[TMetadata, TView] {
	var view TView
	return DeterministicMessageObjectCreator[TMetadata, TView]{
		common:  newMessageObjectCreator(referenceFormat, messagetype.Name(view.Type())),
		encoder: encoder,
	}
}

// GetReferenceSizeBytes returns the size of references to the objects
// created by the creator.
func (c DeterministicMessageObjectCreator[TMetadata, TView]) GetReferenceSizeBytes() int {
	return c.common.referenceFormat.GetReferenceSizeBytes()
}

// GetDecodingParametersSizeBytes returns the size of the decoding
// parameters of the objects created by the creator.
func (c DeterministicMessageObjectCreator[TMetadata, TView]) GetDecodingParametersSizeBytes() int {
	return c.encoder.GetDecodingParametersSizeBytes()
}

// CreateObject marshals and encodes a message, returning the resulting
// object without capturing it. This can be used if the object needs to
// be inspected before it is captured.
func (c DeterministicMessageObjectCreator[TMetadata, TView]) CreateObject(m PatchedMessage[protorecord.Built[TView], TMetadata]) (Decodable[CreatedObject[TMetadata]], error) {
	references, metadata := m.Patcher.SortAndSetReferences()
	referencesSizeBytes := len(references) * c.common.referenceFormat.GetReferenceSizeBytes()
	buf, err := marshalIntoObjectBuffer(m.Message, referencesSizeBytes, c.encoder)
	if err != nil {
		m.Discard()
		return Decodable[CreatedObject[TMetadata]]{}, err
	}
	encodedData, decodingParameters, err := c.encoder.EncodeBinary(buf, referencesSizeBytes)
	if err != nil {
		m.Discard()
		return Decodable[CreatedObject[TMetadata]]{}, err
	}
	createdObject, err := newCreatedObject(c.common, references, metadata, encodedData)
	if err != nil {
		m.Discard()
		return Decodable[CreatedObject[TMetadata]]{}, err
	}
	decodableObject, err := NewDecodable(createdObject, decodingParameters)
	if err != nil {
		m.Discard()
		return Decodable[CreatedObject[TMetadata]]{}, err
	}
	return decodableObject, nil
}

// WriteObject marshals and encodes a message, and captures the
// resulting object. The metadata entry that is returned can be passed
// to ReferencePatcher.AddDecodableReference() to let another message
// refer to the object.
func (c DeterministicMessageObjectCreator[TMetadata, TView]) WriteObject(
	ctx context.Context,
	capturer CreatedObjectCapturer[TMetadata],
	m PatchedMessage[protorecord.Built[TView], TMetadata],
) (Decodable[MetadataEntry[TMetadata]], error) {
	createdObject, err := c.CreateObject(m)
	if err != nil {
		return Decodable[MetadataEntry[TMetadata]]{}, err
	}
	metadataEntry, err := createdObject.Value.Capture(ctx, capturer)
	if err != nil {
		return Decodable[MetadataEntry[TMetadata]]{}, err
	}
	return CopyDecodable(createdObject, metadataEntry), nil
}

// KeyedMessageObjectCreator creates objects containing messages of a
// given type, encoding them using decoding parameters that are
// provided by the caller. This is needed when the decoding parameters
// of an object must be derivable from something other than its
// contents, as is the case for objects referenced by tags.
//
// Like DeterministicMessageObjectCreator, it records the sizes of the
// objects it creates.
type KeyedMessageObjectCreator[TMetadata ReferenceMetadata, TView any] struct {
	common  messageObjectCreator
	encoder model_encoding.KeyedBinaryEncoder
}

// NewKeyedMessageObjectCreator creates a KeyedMessageObjectCreator for
// messages of type TView, which uses the provided encoder.
func NewKeyedMessageObjectCreator[
	TMetadata ReferenceMetadata,
	TView messagetype.TemplateArgument[TView],
](
	referenceFormat object.ReferenceFormat,
	encoder model_encoding.KeyedBinaryEncoder,
) KeyedMessageObjectCreator[TMetadata, TView] {
	var view TView
	return KeyedMessageObjectCreator[TMetadata, TView]{
		common:  newMessageObjectCreator(referenceFormat, messagetype.Name(view.Type())),
		encoder: encoder,
	}
}

// CreateObject marshals and encodes a message using the provided
// decoding parameters, returning the resulting object without capturing
// it.
func (c KeyedMessageObjectCreator[TMetadata, TView]) CreateObject(m PatchedMessage[protorecord.Built[TView], TMetadata], decodingParameters []byte) (CreatedObject[TMetadata], error) {
	references, metadata := m.Patcher.SortAndSetReferences()
	referencesSizeBytes := len(references) * c.common.referenceFormat.GetReferenceSizeBytes()
	buf, err := marshalIntoObjectBuffer(m.Message, referencesSizeBytes, c.encoder)
	if err != nil {
		m.Discard()
		return CreatedObject[TMetadata]{}, err
	}
	encodedData, err := c.encoder.EncodeBinary(buf, referencesSizeBytes, decodingParameters)
	if err != nil {
		m.Discard()
		return CreatedObject[TMetadata]{}, err
	}
	createdObject, err := newCreatedObject(c.common, references, metadata, encodedData)
	if err != nil {
		m.Discard()
		return CreatedObject[TMetadata]{}, err
	}
	return createdObject, nil
}

// WriteObject marshals and encodes a message using the provided
// decoding parameters, and captures the resulting object.
func (c KeyedMessageObjectCreator[TMetadata, TView]) WriteObject(
	ctx context.Context,
	capturer CreatedObjectCapturer[TMetadata],
	m PatchedMessage[protorecord.Built[TView], TMetadata],
	decodingParameters []byte,
) (MetadataEntry[TMetadata], error) {
	createdObject, err := c.CreateObject(m, decodingParameters)
	if err != nil {
		return MetadataEntry[TMetadata]{}, err
	}
	return createdObject.Capture(ctx, capturer)
}

// messageObjectCreator contains the parts that are common to
// DeterministicMessageObjectCreator and KeyedMessageObjectCreator. It
// does not depend on the type of metadata, so that the creators can
// still be converted to creators for other types of metadata.
type messageObjectCreator struct {
	referenceFormat  object.ReferenceFormat
	createdSizeBytes prometheus.Observer
	monitor          messageObjectMonitor
}

// newMessageObjectCreator creates the common parts of a creator of
// objects containing messages of a given type. As this requires looking
// up the histograms, it should be called once per creator, instead of
// once per object.
func newMessageObjectCreator(referenceFormat object.ReferenceFormat, typeName string) messageObjectCreator {
	messageObjectCreatorPrometheusMetrics.Do(func() {
		prometheus.MustRegister(messageObjectCreatorObjectsCreatedSizeBytes)
		prometheus.MustRegister(messageObjectCreatorObjectsWrittenSizeBytes)
	})
	return messageObjectCreator{
		referenceFormat:  referenceFormat,
		createdSizeBytes: messageObjectCreatorObjectsCreatedSizeBytes.WithLabelValues(typeName),
		monitor: messageObjectMonitor{
			writtenSizeBytes: messageObjectCreatorObjectsWrittenSizeBytes.WithLabelValues(typeName),
		},
	}
}

// newCreatedObject creates an object from data that was encoded by a
// creator and the outgoing references of the message it contains, and
// records its size.
func newCreatedObject[TMetadata ReferenceMetadata](
	c messageObjectCreator,
	references object.OutgoingReferencesList[object.LocalReference],
	metadata []TMetadata,
	encodedData []byte,
) (CreatedObject[TMetadata], error) {
	contents, err := c.referenceFormat.NewContents(references, encodedData)
	if err != nil {
		return CreatedObject[TMetadata]{}, err
	}
	c.createdSizeBytes.Observe(float64(contents.GetSizeBytes()))
	return CreatedObject[TMetadata]{
		Contents: contents,
		Metadata: metadata,
		Monitor:  c.monitor,
	}, nil
}

// messageObjectMonitor is the CreatedObjectMonitor of objects created
// by a MessageObjectCreator. It records the sizes of objects that are
// written to storage in a Prometheus metric, labeled with the name of
// the type of message they contain.
type messageObjectMonitor struct {
	writtenSizeBytes prometheus.Observer
}

func (m messageObjectMonitor) ReportWritten(sizeBytes int) {
	m.writtenSizeBytes.Observe(float64(sizeBytes))
}
