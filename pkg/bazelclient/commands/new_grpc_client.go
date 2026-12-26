package commands

import (
	"errors"
	"fmt"
	"net/url"

	"bonanza.build/pkg/bazelclient/arguments"

	grpc_pb "github.com/buildbarn/bb-storage/pkg/proto/configuration/grpc"
	tls_pb "github.com/buildbarn/bb-storage/pkg/proto/configuration/tls"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/security/advancedtls"
)

// NewGRPCClientConfiguration converts an endpoint that was provided on
// the command line using flags such as --remote_cache to a gRPC client
// configuration message, so that it can be embedded into configuration
// files of other tools.
func NewGRPCClientConfiguration(endpoint string) (*grpc_pb.ClientConfiguration, error) {
	target, useTLS, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	clientConfiguration := &grpc_pb.ClientConfiguration{Address: target}
	if useTLS {
		clientConfiguration.Tls = &tls_pb.ClientConfiguration{}
	}
	return clientConfiguration, nil
}

// parseEndpoint returns the gRPC target corresponding to an endpoint,
// and whether TLS should be used to connect to it.
func parseEndpoint(endpoint string) (string, bool, error) {
	endpointURL, err := url.Parse(endpoint)
	if err != nil {
		return "", false, fmt.Errorf("invalid URL: %w", err)
	}
	switch endpointURL.Scheme {
	case "grpc":
		return endpointURL.Host, false, nil
	case "grpcs":
		return endpointURL.Host, true, nil
	case "unix":
		return endpoint, false, nil
	default:
		return "", false, errors.New("scheme is not supported")
	}
}

// NewGRPCClient creates a gRPC client for an endpoint that was provided
// on the command line using flags such as --remote_cache and
// --remote_executor.
func NewGRPCClient(endpoint string, commonFlags *arguments.CommonFlags) (*grpc.ClientConn, error) {
	configuration, err := NewGRPCClientConfiguration(endpoint)
	if err != nil {
		return nil, err
	}
	return NewGRPCClientFromConfiguration(configuration)
}

// NewGRPCClientFromConfiguration creates a gRPC client from a
// configuration message that was returned by
// NewGRPCClientConfiguration().
func NewGRPCClientFromConfiguration(configuration *grpc_pb.ClientConfiguration) (*grpc.ClientConn, error) {
	clientCredentials := insecure.NewCredentials()
	if configuration.Tls != nil {
		var err error
		clientCredentials, err = advancedtls.NewClientCreds(&advancedtls.Options{})
		if err != nil {
			return nil, fmt.Errorf("failed to create TLS client credentials: %w", err)
		}
	}
	return grpc.NewClient(configuration.Address, grpc.WithTransportCredentials(clientCredentials))
}
