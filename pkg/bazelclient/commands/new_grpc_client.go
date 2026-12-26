package commands

import (
	"errors"
	"fmt"
	"net/url"

	"bonanza.build/pkg/bazelclient/arguments"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/security/advancedtls"
)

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
	target, useTLS, err := parseEndpoint(endpoint)
	if err != nil {
		return nil, err
	}

	clientCredentials := insecure.NewCredentials()
	if useTLS {
		clientCredentials, err = advancedtls.NewClientCreds(&advancedtls.Options{})
		if err != nil {
			return nil, fmt.Errorf("failed to create TLS client credentials: %w", err)
		}
	}

	return grpc.NewClient(target, grpc.WithTransportCredentials(clientCredentials))
}
