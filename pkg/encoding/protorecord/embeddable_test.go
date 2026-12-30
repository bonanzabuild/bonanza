package protorecord_test

import (
	"reflect"
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	testlinks_pb "bonanza.build/pkg/proto/encoding/protorecord/testlinks"
	testmessages_pb "bonanza.build/pkg/proto/encoding/protorecord/testmessages"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestEmbeddable(t *testing.T) {
	// Views of messages having option not_directly_embeddable set
	// should not implement Embeddable, meaning that they can't be
	// embedded on their own. Messages containing them can still be
	// embedded.
	_, ok := any(testmessages_pb.NotDirectlyEmbeddableView{}).(protorecord.Embeddable)
	require.False(t, ok)
	_, ok = any(testmessages_pb.ContainsNotDirectlyEmbeddableView{}).(protorecord.Embeddable)
	require.True(t, ok)

	// Lists of links are embeddable, as their indices need to be
	// rewritten. Lists of scalars should be embedded by calling
	// Built() instead.
	_, ok = any(protorecord.RepeatedLink[testlinks_pb.Link]{}).(protorecord.Embeddable)
	require.True(t, ok)
	for _, list := range []any{
		protorecord.RepeatedBool{},
		protorecord.RepeatedBytes{},
		protorecord.RepeatedFloat[float64]{},
		protorecord.RepeatedInt[int32]{},
		protorecord.RepeatedString{},
	} {
		_, ok = list.(protorecord.Embeddable)
		require.False(t, ok, "%T", list)
	}
}

func TestRepeatedScalarsBuilt(t *testing.T) {
	// Lists of scalars should be copied to other messages as is,
	// regardless of the number of values they contain.
	for _, builder := range []*testmessages_pb.RepeatedScalarsBuilder{
		{},
		(&testmessages_pb.RepeatedScalarsBuilder{}).
			SetInt32(protorecord.BuildRepeatedInt[int32](0)).
			SetString_(protorecord.BuildRepeatedString("")),
		(&testmessages_pb.RepeatedScalarsBuilder{}).
			SetBool(protorecord.BuildRepeatedBool(true, false, true)).
			SetBytes(protorecord.BuildRepeatedBytes([]byte{1}, []byte{2, 3})).
			SetDouble(protorecord.BuildRepeatedFloat(1.5, -2.25)).
			SetInt32(protorecord.BuildRepeatedInt[int32](1, -2, 3)).
			SetString_(protorecord.BuildRepeatedString("hello", "world")),
	} {
		expected := util.Must(protorecord.Marshal(builder.Build()))
		view := util.Must(protorecord.Parse[testmessages_pb.RepeatedScalarsView](expected, 0))
		actual := util.Must(protorecord.Marshal((&testmessages_pb.RepeatedScalarsBuilder{}).
			SetBool(view.GetBool().Built()).
			SetBytes(view.GetBytes().Built()).
			SetDouble(view.GetDouble().Built()).
			SetInt32(view.GetInt32().Built()).
			SetString_(view.GetString_().Built()).
			Build()))
		require.Equal(t, expected, actual)
	}
}

func TestRepeatedScalarsBuiltEmpty(t *testing.T) {
	// Lists copied from absent fields should be unset, so that
	// fields set to them are cleared.
	var view testmessages_pb.RepeatedScalarsView
	require.False(t, view.GetBool().Built().IsSet())
	require.False(t, view.GetBytes().Built().IsSet())
	require.False(t, view.GetDouble().Built().IsSet())
	require.False(t, view.GetInt32().Built().IsSet())
	require.False(t, view.GetString_().Built().IsSet())
}

func TestRepeatedCompositesNotBuilt(t *testing.T) {
	// Lists of links and messages should not provide a Built()
	// method, even though their representation is shared with lists
	// of scalars. Copying them verbatim would not rewrite the
	// indices of links.
	_, ok := reflect.TypeFor[protorecord.RepeatedInt[int32]]().MethodByName("Built")
	require.True(t, ok)
	_, ok = reflect.TypeFor[protorecord.RepeatedLink[testlinks_pb.Link]]().MethodByName("Built")
	require.False(t, ok)
	_, ok = reflect.TypeFor[protorecord.RepeatedMessage[testmessages_pb.ScalarsView]]().MethodByName("Built")
	require.False(t, ok)
}
