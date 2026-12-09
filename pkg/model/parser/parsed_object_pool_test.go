package parser_test

import (
	"bytes"
	"context"
	"testing"
	"unique"

	model_core "bonanza.build/pkg/model/core"
	model_encoding "bonanza.build/pkg/model/encoding"
	model_parser "bonanza.build/pkg/model/parser"
	"bonanza.build/pkg/storage/object"

	"github.com/buildbarn/bb-storage/pkg/eviction"
	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

type mapRawObjectReader struct {
	objects map[object.LocalReference]model_core.Message[[]byte, object.LocalReference]
	reads   map[object.LocalReference]int
}

func (r *mapRawObjectReader) ReadObject(ctx context.Context, reference object.LocalReference) (model_core.Message[[]byte, object.LocalReference], error) {
	r.reads[reference]++
	return r.objects[reference], nil
}

type staticDecoder struct {
	decoded map[string][]byte
}

func (d *staticDecoder) DecodeBinary(in, parameters []byte) ([]byte, error) {
	return d.decoded[string(in)], nil
}

func (*staticDecoder) AppendUniqueDecodingKeys(keys []unique.Handle[any]) []unique.Handle[any] {
	return append(keys, unique.Make[any]("staticDecoder"))
}

func (*staticDecoder) GetDecodingParametersSizeBytes() int {
	return 0
}

func (*staticDecoder) IsAutoDetecting() bool {
	return false
}

func TestParsedObjectPoolChargesDecodedSize(t *testing.T) {
	ctx := context.Background()

	// Two compressed objects: 10 bytes on disk each, 60 bytes each once decoded.
	// A pool with a 100-byte limit fits one decoded object (60 bytes) but must
	// evict the first when the second is inserted (120 > 100), even though both
	// would have fit under compressed-size accounting (20 <= 100).
	ref1 := object.MustNewSHA256V1LocalReference("1111111111111111111111111111111111111111111111111111111111111111", 10, 0, 0, 0)
	ref2 := object.MustNewSHA256V1LocalReference("2222222222222222222222222222222222222222222222222222222222222222", 10, 0, 0, 0)

	raw1 := []byte("0123456789")
	raw2 := []byte("abcdefghij")
	decoded1 := bytes.Repeat([]byte("a"), 60)
	decoded2 := bytes.Repeat([]byte("b"), 60)

	rawReader := &mapRawObjectReader{
		objects: map[object.LocalReference]model_core.Message[[]byte, object.LocalReference]{
			ref1: model_core.NewSimpleMessage[object.LocalReference](raw1),
			ref2: model_core.NewSimpleMessage[object.LocalReference](raw2),
		},
		reads: map[object.LocalReference]int{},
	}

	decoder := model_encoding.BinaryDecoder(&staticDecoder{
		decoded: map[string][]byte{
			string(raw1): decoded1,
			string(raw2): decoded2,
		},
	})

	pool := model_parser.NewParsedObjectPool(
		eviction.NewLRUSet[model_parser.ParsedObjectEvictionKey](),
		10,
		100,
	)
	ingester := model_parser.NewParsedObjectPoolIngester(pool, rawReader)
	reader := model_parser.LookupParsedObjectReader(
		ingester,
		model_parser.NewEncodedObjectParser[object.LocalReference](decoder),
	)

	dRef1 := util.Must(model_core.NewDecodable(ref1, nil))
	dRef2 := util.Must(model_core.NewDecodable(ref2, nil))

	got1, err := reader.ReadObject(ctx, dRef1)
	require.NoError(t, err)
	require.Equal(t, decoded1, got1.Message)
	require.Equal(t, 1, rawReader.reads[ref1])

	// Cache hit on ref1 while it is still within the 100-byte budget.
	got1Again, err := reader.ReadObject(ctx, dRef1)
	require.NoError(t, err)
	require.Equal(t, decoded1, got1Again.Message)
	require.Equal(t, 1, rawReader.reads[ref1])

	// Reading ref2 (60 decoded bytes) exceeds 100 bytes total and evicts ref1.
	got2, err := reader.ReadObject(ctx, dRef2)
	require.NoError(t, err)
	require.Equal(t, decoded2, got2.Message)
	require.Equal(t, 1, rawReader.reads[ref2])

	// Reading ref1 again must miss and re-read from rawReader, and evict ref2.
	_, err = reader.ReadObject(ctx, dRef1)
	require.NoError(t, err)
	require.Equal(t, 2, rawReader.reads[ref1])

	// Reading ref1 a third time must hit, proving ref2's decoded size was credited
	// back on eviction so ref1 stayed resident.
	_, err = reader.ReadObject(ctx, dRef1)
	require.NoError(t, err)
	require.Equal(t, 2, rawReader.reads[ref1])
}
