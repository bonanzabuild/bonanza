package remoteexecution_test

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"io"
	"testing"

	remoteexecution_pb "bonanza.build/pkg/proto/remoteexecution"
	"bonanza.build/pkg/remoteexecution"

	"github.com/stretchr/testify/require"

	"google.golang.org/grpc"
)

type fakeExecuteStream struct {
	grpc.ServerStreamingClient[remoteexecution_pb.ExecuteResponse]
	responses []*remoteexecution_pb.ExecuteResponse
	index     int
}

func (s *fakeExecuteStream) Recv() (*remoteexecution_pb.ExecuteResponse, error) {
	if s.index >= len(s.responses) {
		return nil, io.EOF
	}
	r := s.responses[s.index]
	s.index++
	return r, nil
}

type fakeExecutionClient struct {
	responses []*remoteexecution_pb.ExecuteResponse
}

func (c *fakeExecutionClient) Execute(ctx context.Context, in *remoteexecution_pb.ExecuteRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[remoteexecution_pb.ExecuteResponse], error) {
	return &fakeExecuteStream{responses: c.responses}, nil
}

func (fakeExecutionClient) WaitExecution(ctx context.Context, in *remoteexecution_pb.WaitExecutionRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[remoteexecution_pb.ExecuteResponse], error) {
	panic("not implemented")
}

func TestRemoteClientWorkerIDObserver(t *testing.T) {
	clientKey, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)
	platformKey, err := ecdh.P256().GenerateKey(rand.Reader)
	require.NoError(t, err)

	fakeClient := &fakeExecutionClient{
		responses: []*remoteexecution_pb.ExecuteResponse{
			remoteexecution_pb.ExecuteResponse_builder{
				Queued: &remoteexecution_pb.ExecuteResponse_Queued{},
			}.Build(),
			remoteexecution_pb.ExecuteResponse_builder{
				Executing: remoteexecution_pb.ExecuteResponse_Executing_builder{
					WorkerId: map[string]string{"pod": "builder-1"},
				}.Build(),
			}.Build(),
			remoteexecution_pb.ExecuteResponse_builder{
				Executing: remoteexecution_pb.ExecuteResponse_Executing_builder{
					WorkerId: map[string]string{"pod": "builder-1"},
				}.Build(),
			}.Build(),
			remoteexecution_pb.ExecuteResponse_builder{
				Executing: remoteexecution_pb.ExecuteResponse_Executing_builder{
					WorkerId: map[string]string{"pod": "builder-2"},
				}.Build(),
			}.Build(),
		},
	}

	var observed []map[string]string
	ctx := remoteexecution.ContextWithWorkerIDObserver(t.Context(), func(workerID map[string]string) {
		observed = append(observed, workerID)
	})
	client := remoteexecution.NewRemoteClient(fakeClient, clientKey, nil)
	var result []byte
	var errOut error
	for range client.RunAction(ctx, platformKey.PublicKey(), []byte("action"), nil, &result, &errOut) {
	}
	require.Equal(t, []map[string]string{
		{"pod": "builder-1"},
		{"pod": "builder-2"},
	}, observed)
}
