package credentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	credentials_pb "bonanza.build/pkg/proto/credentials"

	"github.com/buildbarn/bb-storage/pkg/auth"
	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/digest"
	"github.com/buildbarn/bb-storage/pkg/util"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// grantKey is the key under which grants are stored. Grants are
// stored by their hash, so that the grants themselves aren't retained
// by the server.
type grantKey [sha256.Size]byte

type grant struct {
	creatorAuthenticationMetadata *auth.AuthenticationMetadata
	hostCredentials               map[string]http.Header
	expirationTime                time.Time
}

type server struct {
	clock                clock.Clock
	maximumGrantLifetime time.Duration
	hostPolicies         []HostPolicy
	serverCredentials    map[string]http.Header

	lock   sync.Mutex
	grants map[grantKey]*grant
}

// NewServer creates a gRPC server for the Credentials service. It
// stores grants in memory, meaning that they are lost when the
// process restarts.
//
// Credentials provided by clients as part of grants take precedence
// over serverCredentials, which the server hands out on behalf of any
// build that the policy of the host permits.
func NewServer(clock clock.Clock, maximumGrantLifetime time.Duration, hostPolicies []HostPolicy, serverCredentials map[string]http.Header) credentials_pb.CredentialsServer {
	return &server{
		clock:                clock,
		maximumGrantLifetime: maximumGrantLifetime,
		hostPolicies:         hostPolicies,
		serverCredentials:    serverCredentials,
		grants:               map[grantKey]*grant{},
	}
}

func (s *server) CreateGrant(ctx context.Context, request *credentials_pb.CreateGrantRequest) (*credentials_pb.CreateGrantResponse, error) {
	lifetime := s.maximumGrantLifetime
	if requestedLifetime := request.GetLifetime(); requestedLifetime != nil {
		if err := requestedLifetime.CheckValid(); err != nil {
			return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid lifetime")
		}
		if d := requestedLifetime.AsDuration(); d > 0 && d < lifetime {
			lifetime = d
		}
	}

	hostCredentials := map[string]http.Header{}
	for _, hc := range request.GetHostCredentials() {
		host := hc.GetHost()
		if host == "" || strings.ContainsAny(host, "/:@") {
			return nil, status.Errorf(codes.InvalidArgument, "Invalid host name %#v", host)
		}
		if _, ok := hostCredentials[host]; ok {
			return nil, status.Errorf(codes.InvalidArgument, "Multiple credentials provided for host %#v", host)
		}
		headers := http.Header{}
		for _, header := range hc.GetHeaders() {
			for _, value := range header.GetValues() {
				headers.Add(header.GetName(), value)
			}
		}
		hostCredentials[host] = headers
	}

	var grantValue [32]byte
	rand.Read(grantValue[:])
	now := s.clock.Now()
	expirationTime := now.Add(lifetime)

	s.lock.Lock()
	// Remove grants that have expired, so that their credentials
	// aren't retained any longer than necessary.
	for key, g := range s.grants {
		if !now.Before(g.expirationTime) {
			delete(s.grants, key)
		}
	}
	s.grants[sha256.Sum256(grantValue[:])] = &grant{
		creatorAuthenticationMetadata: auth.AuthenticationMetadataFromContext(ctx),
		hostCredentials:               hostCredentials,
		expirationTime:                expirationTime,
	}
	s.lock.Unlock()

	return credentials_pb.CreateGrantResponse_builder{
		Grant:          grantValue[:],
		ExpirationTime: timestamppb.New(expirationTime),
	}.Build(), nil
}

func (s *server) getGrant(grantValue []byte) (*grant, bool) {
	s.lock.Lock()
	defer s.lock.Unlock()
	g, ok := s.grants[sha256.Sum256(grantValue)]
	if !ok {
		return nil, false
	}
	if !s.clock.Now().Before(g.expirationTime) {
		delete(s.grants, sha256.Sum256(grantValue))
		return nil, false
	}
	return g, true
}

func (s *server) GetCredentials(ctx context.Context, request *credentials_pb.GetCredentialsRequest) (*credentials_pb.GetCredentialsResponse, error) {
	g, ok := s.getGrant(request.GetGrant())
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "Grant is unknown or has expired")
	}
	expires := timestamppb.New(g.expirationTime)

	uri, err := url.Parse(request.GetUri())
	if err != nil {
		return nil, util.StatusWrapWithCode(err, codes.InvalidArgument, "Invalid URI")
	}
	host := uri.Hostname()
	if host == "" {
		return nil, status.Errorf(codes.InvalidArgument, "URI %#v has no host", request.GetUri())
	}

	// Determine which credentials exist for the host. If none
	// exist, the URI can be accessed without them.
	headers, ok := g.hostCredentials[host]
	if !ok {
		headers, ok = s.serverCredentials[host]
		if !ok {
			return credentials_pb.GetCredentialsResponse_builder{
				Expires: expires,
			}.Build(), nil
		}
	}

	// Credentials for hosts that no policy lists are never handed
	// out, even if the client provided them.
	var policy *HostPolicy
	for i := range s.hostPolicies {
		if s.hostPolicies[i].matches(host) {
			policy = &s.hostPolicies[i]
			break
		}
	}
	if policy == nil {
		return nil, status.Errorf(codes.PermissionDenied, "No policy permits handing out credentials for host %#v", host)
	}
	if err := auth.AuthorizeSingleInstanceName(
		auth.NewContextWithAuthenticationMetadata(ctx, g.creatorAuthenticationMetadata),
		policy.BuildAuthorizer,
		digest.EmptyInstanceName,
	); err != nil {
		return nil, util.StatusWrapfWithCode(err, codes.PermissionDenied, "Build is not permitted to obtain credentials for host %#v", host)
	}
	if err := auth.AuthorizeSingleInstanceName(ctx, policy.WorkerAuthorizer, digest.EmptyInstanceName); err != nil {
		return nil, util.StatusWrapfWithCode(err, codes.PermissionDenied, "Worker is not permitted to receive credentials for host %#v", host)
	}

	responseHeaders := make([]*credentials_pb.Header, 0, len(headers))
	for _, name := range slices.Sorted(maps.Keys(headers)) {
		responseHeaders = append(responseHeaders, credentials_pb.Header_builder{
			Name:   name,
			Values: headers[name],
		}.Build())
	}
	return credentials_pb.GetCredentialsResponse_builder{
		Headers: responseHeaders,
		Expires: expires,
	}.Build(), nil
}
