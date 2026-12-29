package command

import (
	"testing"
	"time"

	runner_pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	re_runner "github.com/buildbarn/bb-remote-execution/pkg/runner"
	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func TestParseSourceDateEpoch(t *testing.T) {
	for value, expected := range map[string]time.Time{
		"0":            time.Unix(0, 0),
		"007":          time.Unix(7, 0),
		"1320937200":   time.Unix(1320937200, 0),
		"253402300799": time.Unix(253402300799, 0),
	} {
		t.Run(value, func(t *testing.T) {
			inputTime, err := parseSourceDateEpoch(re_runner.NewPlainStringTemplate(value))
			require.NoError(t, err)
			require.True(t, expected.Equal(inputTime), inputTime)
		})
	}

	for _, value := range []string{
		"",
		"-1",
		"+5",
		" 1",
		"1 ",
		"1.5",
		"1e3",
		"0x10",
		"1_000",
		"12x",
		"253402300800",
		"18446744073709551616",
	} {
		t.Run(value, func(t *testing.T) {
			_, err := parseSourceDateEpoch(re_runner.NewPlainStringTemplate(value))
			testutil.RequireEqualStatus(t, status.Errorf(codes.InvalidArgument, "Environment variable \"SOURCE_DATE_EPOCH\" has value %#v, which is not a non-negative integer number of seconds of at most 253402300799 (9999-12-31T23:59:59Z)", value), err)
		})
	}

	t.Run("TemplateDirective", func(t *testing.T) {
		_, err := parseSourceDateEpoch(&runner_pb.StringTemplate{
			Prefix: "1",
			Parts: []*runner_pb.StringTemplate_Part{{
				Directive: &runner_pb.StringTemplate_Part_BuildDirectoryAbsolutePath{
					BuildDirectoryAbsolutePath: &emptypb.Empty{},
				},
			}},
		})
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Environment variable \"SOURCE_DATE_EPOCH\" has value \"1\" followed by the path of the input root directory, so it is not a non-negative integer number of seconds of at most 253402300799 (9999-12-31T23:59:59Z)"), err)
	})
}
