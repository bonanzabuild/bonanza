package analysis

import (
	"testing"

	"bonanza.build/pkg/encoding/protorecord"
	"bonanza.build/pkg/encoding/protorecord/wellknown"
	model_command "bonanza.build/pkg/model/command"
	model_command_pb "bonanza.build/pkg/proto/model/command"

	"github.com/buildbarn/bb-storage/pkg/util"
	"github.com/stretchr/testify/require"
)

func TestNewActionEnvironment(t *testing.T) {
	marshal := func(environment map[string]protorecord.Built[model_command_pb.StringTemplateView]) map[string][]byte {
		marshaled := map[string][]byte{}
		for name, value := range environment {
			marshaled[name] = util.Must(protorecord.Marshal(value))
		}
		return marshaled
	}
	jobserverMakeflags := func(prefix string) protorecord.Built[model_command_pb.StringTemplateView] {
		return (&model_command_pb.StringTemplateBuilder{}).
			SetPrefix(prefix).
			SetParts(protorecord.BuildRepeatedMessage(
				(&model_command_pb.StringTemplate_PartBuilder{}).
					SetJobserverFifoAbsolutePath((&wellknown.EmptyBuilder{}).Build()).
					Build(),
			)).
			Build()
	}

	t.Run("WithoutJobserver", func(t *testing.T) {
		// MAKEFLAGS should be left alone if the action does not
		// declare that it supports the jobserver.
		require.Equal(
			t,
			marshal(map[string]protorecord.Built[model_command_pb.StringTemplateView]{
				"MAKEFLAGS": model_command.NewPlainStringTemplate("-j8"),
				"PATH":      model_command.NewPlainStringTemplate("/bin"),
			}),
			marshal(newActionEnvironment(
				map[string]string{"MAKEFLAGS": "-j8", "PATH": "/bin"},
				map[string]string{"no-remote": ""},
			)),
		)
	})

	t.Run("CreateMakeflags", func(t *testing.T) {
		require.Equal(
			t,
			marshal(map[string]protorecord.Built[model_command_pb.StringTemplateView]{
				"MAKEFLAGS": jobserverMakeflags("--jobserver-auth=fifo:"),
				"PATH":      model_command.NewPlainStringTemplate("/bin"),
			}),
			marshal(newActionEnvironment(
				map[string]string{"PATH": "/bin"},
				map[string]string{"supports-jobserver": "1"},
			)),
		)
	})

	t.Run("AppendToMakeflags", func(t *testing.T) {
		require.Equal(
			t,
			marshal(map[string]protorecord.Built[model_command_pb.StringTemplateView]{
				"MAKEFLAGS": jobserverMakeflags("-k --jobserver-auth=fifo:"),
			}),
			marshal(newActionEnvironment(
				map[string]string{"MAKEFLAGS": "-k"},
				map[string]string{"supports-jobserver": ""},
			)),
		)
	})
}
