package build

import (
	"testing"

	model_evaluation "bonanza.build/pkg/model/evaluation"
	model_evaluation_pb "bonanza.build/pkg/proto/model/evaluation"

	"github.com/stretchr/testify/require"
)

func TestFormatHoistedKeys(t *testing.T) {
	require.Equal(
		t,
		hoistedKeysFileHeader,
		formatHoistedKeys(model_evaluation.NewHoistedKeys(nil)),
	)
	require.Equal(
		t,
		hoistedKeysFileHeader+`ERASED_KEY 0000000000000123
ERASED_KEY fedcba9876543210
KEY_TYPE 0000000000000007
`,
		formatHoistedKeys(model_evaluation.NewHoistedKeys(map[model_evaluation_pb.KeyReferenceType][]uint64{
			model_evaluation_pb.KeyReferenceType_KEY_TYPE:   {7},
			model_evaluation_pb.KeyReferenceType_ERASED_KEY: {0xfedcba9876543210, 0x123},
		})),
	)
}
