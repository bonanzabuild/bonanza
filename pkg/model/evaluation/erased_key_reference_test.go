package evaluation_test

import (
	"encoding/binary"
	"fmt"
	"slices"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_core "bonanza.build/pkg/model/core"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	model_core_pb "bonanza.build/pkg/proto/model/core"
	model_core_btree_pb "bonanza.build/pkg/proto/model/core/btree"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestGetErasedKeyReference(t *testing.T) {
	referenceFormat := object.SHA256V1ReferenceFormat
	getErasedKeyReference := func(key model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]) model_evaluation.ErasedKeyReference {
		erasedKeyReference, err := model_evaluation.GetErasedKeyReference(key, referenceFormat)
		require.NoError(t, err)
		return erasedKeyReference
	}
	getReferenceKey := func(key model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference]) model_evaluation.ErasedKeyReference {
		reference, err := model_core.ComputeTopLevelMessageReference(key, referenceFormat)
		require.NoError(t, err)
		return model_evaluation.ErasedKeyReference(binary.LittleEndian.Uint64(reference.GetRawReference()))
	}

	t.Run("WithoutLinks", func(t *testing.T) {
		// For keys that don't contain any links, the value
		// should be derived from the reference of the key.
		key1, key2 := cacheTestKey(1), cacheTestKey(2)
		require.Equal(t, getReferenceKey(key1), getErasedKeyReference(key1))
		require.Equal(t, getReferenceKey(key2), getErasedKeyReference(key2))
		require.NotEqual(t, getErasedKeyReference(key1), getErasedKeyReference(key2))
	})

	reference1 := object.MustNewSHA256V1LocalReference("185e3ff1d1d2c9fd0a5b27bf4c9fe3f3a1f5f4f2f1a4d8c2b6e0a9d7c5b3a191", 100, 0, 0, 0)
	reference2 := object.MustNewSHA256V1LocalReference("f7c3bc1d808e04732adf679965ccc34ca7ae3441f0a2f4d6b8c0e2a4c6e80a2c", 200, 0, 0, 0)
	reference3 := object.MustNewSHA256V1LocalReference("3b2a1c0d9e8f7a6b5c4d3e2f1a0b9c8d7e6f5a4b3c2d1e0f9a8b7c6d5e4f3a2b", 300, 0, 0, 0)

	// Keys containing a list of references, and a field that is not
	// a reference.
	newKey := func(decodingParameters string, references ...object.LocalReference) model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference] {
		key, _ := model_core.SortAndSetReferences(model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata]) protorecord.Built[model_core_pb.TopLevelAnyView] {
			links := make([]*model_core_pb.Reference, 0, len(references))
			for _, reference := range references {
				links = append(links, patcher.AddReference(model_core.MetadataEntry[model_core.NoopReferenceMetadata]{
					LocalReference: reference,
				}))
			}
			return model_core.NewTopLevelAny(
				(model_core_pb.AnyView{}).Type(),
				(&model_core_pb.AnyBuilder{}).
					SetValue(model_core.NewTopLevelAny(
						(model_core_pb.WeakDecodableReferenceView{}).Type(),
						(&model_core_pb.WeakDecodableReferenceBuilder{}).SetDecodingParameters([]byte(decodingParameters)),
					)).
					SetReferences(protorecord.BuildRepeatedLink(links...)),
			)
		}))
		return key
	}

	t.Run("WithLinks", func(t *testing.T) {
		// Keys that only differ in the objects they reference
		// have different references, but should share the same
		// value. This should even hold if the order of the
		// references differs, as that affects the indices that
		// are stored in the key.
		key := newKey("a", reference1, reference2)
		require.NotEqual(t, getReferenceKey(key), getReferenceKey(newKey("a", reference1, reference3)))
		require.NotEqual(t, key.Message.Raw(), newKey("a", reference2, reference1).Message.Raw())
		require.NotEqual(t, getReferenceKey(key), getErasedKeyReference(key))
		require.Equal(t, getErasedKeyReference(key), getErasedKeyReference(newKey("a", reference1, reference3)))
		require.Equal(t, getErasedKeyReference(key), getErasedKeyReference(newKey("a", reference2, reference1)))
		require.Equal(t, getErasedKeyReference(key), getErasedKeyReference(newKey("a", reference3, reference2)))

		// A single reference is stored differently from a
		// list of them.
		require.Equal(t, getErasedKeyReference(newKey("a", reference1)), getErasedKeyReference(newKey("a", reference2)))

		// Keys that differ in other ways should not share the
		// same value.
		require.NotEqual(t, getErasedKeyReference(key), getErasedKeyReference(newKey("b", reference1, reference2)))
		require.NotEqual(t, getErasedKeyReference(key), getErasedKeyReference(newKey("a", reference1)))
		require.NotEqual(t, getErasedKeyReference(key), getErasedKeyReference(newKey("a", reference1, reference2, reference3)))

		// The key that was provided should be left intact.
		require.Equal(t, getReferenceKey(newKey("a", reference1, reference2)), getReferenceKey(key))
	})

	t.Run("WithDecodingParameters", func(t *testing.T) {
		// If objects are encrypted, the decoding parameters
		// depend on the contents of the object. Keys that only
		// differ in the objects they reference should therefore
		// also share the same value if these differ.
		newDecodableReference := func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata], reference object.LocalReference, decodingParameters string) protorecord.Built[model_core_pb.DecodableReferenceView] {
			return patcher.AddDecodableReference(util.Must(model_core.NewDecodable(
				model_core.MetadataEntry[model_core.NoopReferenceMetadata]{
					LocalReference: reference,
				},
				[]byte(decodingParameters),
			))).Build()
		}
		newSingularKey := func(reference object.LocalReference, decodingParameters string) model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference] {
			key, _ := model_core.SortAndSetReferences(model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata]) protorecord.Built[model_core_pb.TopLevelAnyView] {
				return model_core.NewTopLevelAny(
					(model_core_pb.DecodableReferenceView{}).Type(),
					newDecodableReference(patcher, reference, decodingParameters),
				)
			}))
			return key
		}
		require.Equal(t, getErasedKeyReference(newSingularKey(reference1, "aaaa")), getErasedKeyReference(newSingularKey(reference2, "bbbb")))
		require.NotEqual(t, getErasedKeyReference(newSingularKey(reference1, "aaaa")), getErasedKeyReference(newSingularKey(reference1, "aaaaa")))

		// This should also apply to references that are part of
		// nested messages and lists. Other fields should not be
		// erased.
		newNestedKey := func(name, decodingParameters string, references ...object.LocalReference) model_core.TopLevelMessage[model_core_pb.TopLevelAnyView, object.LocalReference] {
			key, _ := model_core.SortAndSetReferences(model_core.MustBuildPatchedMessage(func(patcher *model_core.ReferencePatcher[model_core.NoopReferenceMetadata]) protorecord.Built[model_core_pb.TopLevelAnyView] {
				requestedKeys := []protorecord.Built[model_evaluation_pb.KeysView]{
					(&model_evaluation_pb.KeysBuilder{}).
						SetLeaf((&model_core_pb.AnyBuilder{}).
							SetValue(model_core.NewTopLevelAny(
								(model_core_pb.WeakDecodableReferenceView{}).Type(),
								(&model_core_pb.WeakDecodableReferenceBuilder{}).SetDecodingParameters([]byte(name)),
							)).
							Build()).
						Build(),
				}
				for i, reference := range references[1:] {
					requestedKeys = append(requestedKeys, (&model_evaluation_pb.KeysBuilder{}).
						SetParent((&model_core_btree_pb.Node_ParentBuilder[model_core_pb.AnyView, wellknown.EmptyView]{}).
							SetReference(newDecodableReference(patcher, reference, fmt.Sprintf("%s%d", decodingParameters, i+1))).
							Build()).
						Build())
				}
				return model_core.NewTopLevelAny(
					(model_evaluation_pb.ActionView{}).Type(),
					(&model_evaluation_pb.ActionBuilder{}).
						SetOverridesReference(newDecodableReference(patcher, references[0], decodingParameters+"0")).
						SetRequestedKeys(protorecord.BuildRepeatedMessage(requestedKeys...)),
				)
			}))
			return key
		}
		nestedKey := newNestedKey("a", "aaaa", reference1, reference2, reference3)
		require.Equal(t, getErasedKeyReference(nestedKey), getErasedKeyReference(newNestedKey("a", "bbbb", reference3, reference1, reference2)))
		require.NotEqual(t, getErasedKeyReference(nestedKey), getErasedKeyReference(newNestedKey("b", "aaaa", reference1, reference2, reference3)))
	})

	t.Run("Malformed", func(t *testing.T) {
		// Payloads of keys are not validated. If links cannot
		// be located, the key should be used as is, as opposed
		// to failing or crashing.
		valid := newKey("a", reference2, reference1)
		raw := valid.Message.Raw()
		for i := range raw {
			for _, b := range []byte{0x00, 0x01, 0x7f, 0xff} {
				corrupted := slices.Clone(raw)
				corrupted[i] = b
				message, err := protorecord.Parse[model_core_pb.TopLevelAnyView](corrupted, protorecord.UnknownLinkTableSize)
				if err != nil {
					continue
				}
				_, err = model_evaluation.GetErasedKeyReference(model_core.NewTopLevelMessage(message, valid.OutgoingReferences), referenceFormat)
				require.NoError(t, err)
			}
		}
	})
}
