package tag

import (
	"crypto/ed25519"
	"crypto/sha256"
	"time"

	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Value of a tag. Tags can refer to a single root object, and they also
// keep track of a timestamp at which the tag's value was created. The
// timestamp is used to support overwriting tags reliably, as it may be
// used to determine which value is the newest.
type Value struct {
	Reference object.LocalReference
	Timestamp time.Time
}

// NewValueFromProto converts the value of a tag stored in a Protobuf
// message to a native type.
func NewValueFromProto(m *tag_pb.Value, referenceFormat object.ReferenceFormat) (Value, error) {
	if m == nil {
		return Value{}, status.Error(codes.InvalidArgument, "No value provided")
	}

	reference, err := referenceFormat.NewLocalReference(m.GetReference())
	if err != nil {
		return Value{}, util.StatusWrap(err, "Invalid reference")
	}

	timestamp := m.GetTimestamp()
	if err := timestamp.CheckValid(); err != nil {
		return Value{}, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid timestamp")
	}

	return Value{
		Reference: reference,
		Timestamp: timestamp.AsTime(),
	}, nil
}

// Equal returns whether two tag values are equal, namely if they refer
// to the same object and were created at the same point in time.
func (v *Value) Equal(other Value) bool {
	return v.Reference == other.Reference && v.Timestamp.Equal(other.Timestamp)
}

// ToProto converts the value of a tag from the native type to a
// Protobuf message.
func (v *Value) ToProto() *tag_pb.Value {
	return tag_pb.Value_builder{
		Reference: v.Reference.GetRawReference(),
		Timestamp: timestamppb.New(v.Timestamp),
	}.Build()
}

func (v *Value) getSigningInput(keyHash [sha256.Size]byte) ([]byte, error) {
	valueSigningInput, err := proto.Marshal(tag_pb.ValueSigningInput_builder{
		ReferenceFormat: v.Reference.GetReferenceFormat().ToProto(),
		KeyHash:         keyHash[:],
		Value:           v.ToProto(),
	}.Build())
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Failed to marshal value signing input")
	}
	return valueSigningInput, nil
}

// Sign the value of a tag. This allows consumers to validate that the
// value actually corresponds to a given key.
func (v *Value) Sign(privateKey ed25519.PrivateKey, keyHash [sha256.Size]byte) (SignedValue, error) {
	valueSigningInput, err := v.getSigningInput(keyHash)
	if err != nil {
		return SignedValue{}, err
	}
	return SignedValue{
		unvalidated: UnvalidatedSignedValue{
			value:     *v,
			signature: *(*[ed25519.SignatureSize]byte)(ed25519.Sign(privateKey, valueSigningInput)),
		},
	}, nil
}

// SignedValue contains the value of a tag and a signature that has
// been validated against a tag's key. The key itself is not part of
// it, so callers need to keep track of the key for which it was
// validated.
//
// SignedValue wraps UnvalidatedSignedValue, as opposed to having the
// same fields, so that the two types can't be converted into each
// other. Instances can only be obtained by validating a signature,
// using Key.VerifySignature(), NewSignedValueFromProto() or
// UnvalidatedSignedValue.Validate(), or by signing a value, using
// Value.Sign(). The zero value does not hold a validated signature.
type SignedValue struct {
	unvalidated UnvalidatedSignedValue
}

// NewSignedValueFromProto creates a signed value from a Protobuf
// message. It also validates the value's signature.
func NewSignedValueFromProto(m *tag_pb.SignedValue, referenceFormat object.ReferenceFormat, key Key) (SignedValue, error) {
	unvalidatedSignedValue, err := NewUnvalidatedSignedValueFromProto(m, referenceFormat)
	if err != nil {
		return SignedValue{}, err
	}
	return unvalidatedSignedValue.Validate(key)
}

// GetValue returns the value of the tag.
func (sv SignedValue) GetValue() Value {
	return sv.unvalidated.value
}

// GetSignature returns a copy of the signature of the value of the tag.
func (sv SignedValue) GetSignature() *[ed25519.SignatureSize]byte {
	return sv.unvalidated.GetSignature()
}

// Equal returns whether two signed tag values are equal, namely if they
// refer to the same object, were created at the same time, and have the
// same signature.
func (sv SignedValue) Equal(other SignedValue) bool {
	return sv.unvalidated.Equal(other.unvalidated)
}

// ToProto converts the signed value from the native type to a Protobuf
// message.
func (sv SignedValue) ToProto() *tag_pb.SignedValue {
	return sv.unvalidated.ToProto()
}

// ToUnvalidated converts a signed value to an UnvalidatedSignedValue,
// for passing it to code that does not depend on its signature having
// been validated.
func (sv SignedValue) ToUnvalidated() UnvalidatedSignedValue {
	return sv.unvalidated
}

// UnvalidatedSignedValue contains the value of a tag and a signature
// that this process has not validated. Storage shards store these, and
// validate them when they are returned. Storage frontends pass them on
// from storage shards to clients, which validate them again. A
// SignedValue can only be obtained from it by validating it.
type UnvalidatedSignedValue struct {
	value     Value
	signature [ed25519.SignatureSize]byte
}

// NewUnvalidatedSignedValue creates a signed value from a value and a
// signature, without validating the signature.
func NewUnvalidatedSignedValue(value Value, signature [ed25519.SignatureSize]byte) UnvalidatedSignedValue {
	return UnvalidatedSignedValue{
		value:     value,
		signature: signature,
	}
}

// NewUnvalidatedSignedValueFromProto creates a signed value from a
// Protobuf message, without validating the signature.
func NewUnvalidatedSignedValueFromProto(m *tag_pb.SignedValue, referenceFormat object.ReferenceFormat) (UnvalidatedSignedValue, error) {
	if m == nil {
		return UnvalidatedSignedValue{}, status.Error(codes.InvalidArgument, "No signed value provided")
	}
	value, err := NewValueFromProto(m.GetValue(), referenceFormat)
	if err != nil {
		return UnvalidatedSignedValue{}, err
	}
	signature := m.GetSignature()
	if len(signature) != ed25519.SignatureSize {
		return UnvalidatedSignedValue{}, status.Errorf(codes.InvalidArgument, "Signature is %d bytes in size, while %d bytes were expected", len(signature), ed25519.SignatureSize)
	}
	return UnvalidatedSignedValue{
		value:     value,
		signature: [ed25519.SignatureSize]byte(signature),
	}, nil
}

// Validate the signature of the value against the key of the tag.
func (sv UnvalidatedSignedValue) Validate(key Key) (SignedValue, error) {
	return key.VerifySignature(sv.value, &sv.signature)
}

// GetValue returns the value of the tag.
func (sv UnvalidatedSignedValue) GetValue() Value {
	return sv.value
}

// GetSignature returns a copy of the signature of the value of the tag.
func (sv UnvalidatedSignedValue) GetSignature() *[ed25519.SignatureSize]byte {
	return &sv.signature
}

// Equal returns whether two signed tag values are equal, namely if they
// refer to the same object, were created at the same time, and have the
// same signature.
func (sv UnvalidatedSignedValue) Equal(other UnvalidatedSignedValue) bool {
	return sv.value.Equal(other.value) && sv.signature == other.signature
}

// ToProto converts the signed value from the native type to a Protobuf
// message.
func (sv UnvalidatedSignedValue) ToProto() *tag_pb.SignedValue {
	return tag_pb.SignedValue_builder{
		Value:     sv.value.ToProto(),
		Signature: sv.signature[:],
	}.Build()
}

// AnySignedValue is the constraint for the types of signed values on
// which code operates that does not depend on whether signatures have
// been validated, such as SignedValue and UnvalidatedSignedValue.
type AnySignedValue[T any] interface {
	GetValue() Value
	Equal(other T) bool
	ToProto() *tag_pb.SignedValue
}
