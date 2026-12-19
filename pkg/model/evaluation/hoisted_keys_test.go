package evaluation_test

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	model_evaluation "bonanza.build/pkg/model/evaluation"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestHoistedKeys(t *testing.T) {
	newClass := func(keyReferenceType model_evaluation_pb.KeyReferenceType, keyReferences ...uint64) *model_evaluation_pb.HoistedKeys_ClassBuilder {
		return (&model_evaluation_pb.HoistedKeys_ClassBuilder{}).
			SetKeyReferenceType(keyReferenceType).
			SetKeyReferences(protorecord.BuildRepeatedInt(keyReferences...))
	}
	newView := func(classes ...*model_evaluation_pb.HoistedKeys_ClassBuilder) model_evaluation_pb.HoistedKeysView {
		var built []protorecord.Built[model_evaluation_pb.HoistedKeys_ClassView]
		for _, class := range classes {
			built = append(built, class.Build())
		}
		return protorecord.ToView(
			(&model_evaluation_pb.HoistedKeysBuilder{}).
				SetClasses(protorecord.BuildRepeatedMessage(built...)).
				Build(),
		)
	}

	t.Run("Success", func(t *testing.T) {
		// The order of references, duplicates and empty lists
		// should not affect the resulting message.
		hoistedKeys := model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
			model_evaluation_pb.KeyReferenceType_KEY:        {},
			model_evaluation_pb.KeyReferenceType_KEY_TYPE:   {7},
			model_evaluation_pb.KeyReferenceType_ERASED_KEY: {1 << 63, 3, 5, 3},
		})
		view := protorecord.ToView(hoistedKeys.ToBuilder().Build())
		require.Equal(
			t,
			newView(
				newClass(model_evaluation_pb.KeyReferenceType_ERASED_KEY, 3, 5, 1<<63),
				newClass(model_evaluation_pb.KeyReferenceType_KEY_TYPE, 7),
			).Raw(),
			view.Raw(),
		)

		parsed, err := model_evaluation.NewHoistedKeysFromView(view)
		require.NoError(t, err)
		require.Equal(t, hoistedKeys, parsed)

		type reference struct {
			keyReferenceType model_evaluation_pb.KeyReferenceType
			keyReference     uint64
		}
		var references []reference
		for keyReferenceType, keyReference := range parsed.All() {
			references = append(references, reference{keyReferenceType, keyReference})
		}
		require.Equal(t, []reference{
			{model_evaluation_pb.KeyReferenceType_ERASED_KEY, 3},
			{model_evaluation_pb.KeyReferenceType_ERASED_KEY, 5},
			{model_evaluation_pb.KeyReferenceType_ERASED_KEY, 1 << 63},
			{model_evaluation_pb.KeyReferenceType_KEY_TYPE, 7},
		}, references)

		// References should only match ones of the same type.
		require.False(t, parsed.HasType(model_evaluation_pb.KeyReferenceType_KEY))
		require.True(t, parsed.HasType(model_evaluation_pb.KeyReferenceType_ERASED_KEY))
		require.True(t, parsed.HasType(model_evaluation_pb.KeyReferenceType_KEY_TYPE))
		require.True(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_ERASED_KEY, 3))
		require.True(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_ERASED_KEY, 1<<63))
		require.False(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_ERASED_KEY, 4))
		require.False(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_ERASED_KEY, 7))
		require.False(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_KEY, 3))
		require.True(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_KEY_TYPE, 7))
	})

	t.Run("Empty", func(t *testing.T) {
		parsed, err := model_evaluation.NewHoistedKeysFromView(newView())
		require.NoError(t, err)
		require.Equal(t, model_evaluation.NewHoistedKeys(nil), parsed)
		require.False(t, parsed.Contains(model_evaluation_pb.KeyReferenceType_KEY, 0))
	})

	for name, testCase := range map[string]struct {
		classes []*model_evaluation_pb.HoistedKeys_ClassBuilder
		message string
	}{
		"UnknownType": {
			classes: []*model_evaluation_pb.HoistedKeys_ClassBuilder{newClass(123, 1)},
			message: "Class at index 0 has unknown key reference type 123",
		},
		"DuplicateType": {
			classes: []*model_evaluation_pb.HoistedKeys_ClassBuilder{
				newClass(model_evaluation_pb.KeyReferenceType_KEY, 1),
				newClass(model_evaluation_pb.KeyReferenceType_KEY, 2),
			},
			message: "Key reference type of class at index 1 is not higher than the one before it",
		},
		"NoReferences": {
			classes: []*model_evaluation_pb.HoistedKeys_ClassBuilder{newClass(model_evaluation_pb.KeyReferenceType_KEY_TYPE)},
			message: "Class at index 0 does not contain any key references",
		},
		"UnsortedReferences": {
			classes: []*model_evaluation_pb.HoistedKeys_ClassBuilder{newClass(model_evaluation_pb.KeyReferenceType_KEY, 1, 3, 2)},
			message: "Key reference at index 2 of class at index 0 is not higher than the one before it",
		},
		"DuplicateReferences": {
			classes: []*model_evaluation_pb.HoistedKeys_ClassBuilder{newClass(model_evaluation_pb.KeyReferenceType_KEY, 1, 1)},
			message: "Key reference at index 1 of class at index 0 is not higher than the one before it",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := model_evaluation.NewHoistedKeysFromView(newView(testCase.classes...))
			testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, testCase.message), err)
		})
	}
}
