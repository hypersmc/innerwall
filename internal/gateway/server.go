package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"

	"github.com/innerwall-dev/innerwall/internal/ca"
	"github.com/innerwall-dev/innerwall/internal/compiler"
	"github.com/innerwall-dev/innerwall/internal/enroll"
	innerwallv1 "github.com/innerwall-dev/innerwall/internal/gen/innerwall/v1"
	"github.com/innerwall-dev/innerwall/internal/identity"
	"github.com/innerwall-dev/innerwall/internal/ingest"
	"github.com/innerwall-dev/innerwall/internal/registry"
)

// DesiredStore reads persisted desired state (ADR-0024 decision 7).
type DesiredStore interface {
	// GetTarget returns a workload's desired state with every segment it
	// names and every set those segments reference, read from one
	// snapshot; nil when none is persisted.
	GetTarget(ctx context.Context, id identity.WorkloadID) (*compiler.Target, error)
	// GetPeerSets returns the persisted sets of ids, each with its
	// members and generation.
	GetPeerSets(ctx context.Context, ids []string) (map[string]*compiler.PeerSet, error)
}

// PolicyEvents delivers render announcements and the directives addressed
// to one workload's stream. The store implements it over the database's
// notification channel, so a render or a directive in any process reaches
// the replica holding the workload's stream without anything polling
// (ADR-0002, ADR-0018 as amended).
type PolicyEvents interface {
	ListenPolicyChanges(ctx context.Context, log *slog.Logger, onReady func(), fn func(compiler.Announcement), directed func(compiler.Directive)) error
}

// Deps is what the gateway is built from. Enroll is required. Registry,
// Policies, Engine, and Events are required for the sync stream and Ingest
// for flow telemetry; a deployment that serves enrollment only, such as a
// test harness, may leave them nil, and the corresponding streams then
// refuse with FailedPrecondition.
type Deps struct {
	Enroll   *enroll.Service
	Registry registry.Store
	Policies DesiredStore
	Engine   *compiler.Engine
	Events   PolicyEvents
	// Ingest receives reported flow windows; ReportFlows refuses with
	// FailedPrecondition when nil.
	Ingest *ingest.Service
	// SyncConfig is handed to every agent in HelloAck; DefaultSyncConfig
	// when nil.
	SyncConfig *innerwallv1.SyncConfig
	Log        *slog.Logger
	// Now is the clock; time.Now if nil.
	Now func() time.Time
}

// Server implements EnrollmentService and AgentService.
type Server struct {
	innerwallv1.UnimplementedEnrollmentServiceServer
	innerwallv1.UnimplementedAgentServiceServer

	enroll     *enroll.Service
	registry   registry.Store
	policies   DesiredStore
	sets       *setIndex
	engine     *compiler.Engine
	events     PolicyEvents
	ingest     *ingest.Service
	syncConfig *innerwallv1.SyncConfig
	sessions   *sessions
	// announced counts the announcements this replica's listener has
	// received, so a stream opening can tell whether one arrived while it
	// read its snapshot, before it could be reached by one.
	announced atomic.Uint64
	log       *slog.Logger
	nowFn     func() time.Time
}

// New constructs the service implementation.
func New(d Deps) *Server {
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.SyncConfig == nil {
		d.SyncConfig = DefaultSyncConfig()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Server{
		enroll:     d.Enroll,
		registry:   d.Registry,
		policies:   d.Policies,
		engine:     d.Engine,
		events:     d.Events,
		ingest:     d.Ingest,
		syncConfig: d.SyncConfig,
		sessions:   newSessions(),
		sets:       newSetIndex(),
		log:        d.Log,
		nowFn:      d.Now,
	}
}

func (s *Server) now() time.Time { return s.nowFn() }

// NewGRPCServer builds a gRPC server with the listener's TLS configuration
// (ServerTLSConfig) and the per-service authentication interceptors, which
// re-verify client chains against the same bundle, and registers both
// services on it.
func NewGRPCServer(tlsCfg *tls.Config, srv *Server, opts ...grpc.ServerOption) *grpc.Server {
	auth := &authenticator{roots: tlsCfg.ClientCAs, enroll: srv.enroll, log: srv.log}
	opts = append(opts,
		grpc.Creds(credentials.NewTLS(tlsCfg)),
		grpc.ChainUnaryInterceptor(auth.unary),
		grpc.ChainStreamInterceptor(auth.stream),
	)
	g := grpc.NewServer(opts...)
	innerwallv1.RegisterEnrollmentServiceServer(g, srv)
	innerwallv1.RegisterAgentServiceServer(g, srv)
	return g
}

// Enroll implements EnrollmentService. The token is the credential; no
// identity is read from the connection.
func (s *Server) Enroll(ctx context.Context, req *innerwallv1.EnrollRequest) (*innerwallv1.EnrollResponse, error) {
	hostname := ""
	if req.GetFacts() != nil {
		hostname = req.GetFacts().GetHostname()
	}
	res, err := s.enroll.Enroll(ctx, req.GetProvisioningToken(), req.GetCsrPem(), hostname)
	if err != nil {
		// The token plaintext is never logged; the error carries none of it.
		s.log.Info("enrollment refused", "hostname", hostname, "error", err)
		return nil, toStatus(err)
	}
	labels := make([]*innerwallv1.Label, 0, len(res.Workload.Labels))
	for _, l := range res.Workload.Labels {
		labels = append(labels, &innerwallv1.Label{Key: l.Key, Value: l.Value})
	}
	s.log.Info("workload enrolled", "workload_id", res.Workload.ID, "hostname", hostname, "token_id", res.Workload.TokenID)
	s.afterEnroll(ctx, res.Workload.ID, req.GetFacts())
	return &innerwallv1.EnrollResponse{
		WorkloadId:     res.Workload.ID.String(),
		CertificatePem: res.Credential.CertificatePEM,
		CaBundlePem:    res.Credential.BundlePEM,
		AssignedLabels: labels,
	}, nil
}

// afterEnroll records the facts reported at enrollment and renders so that
// the new workload has a durable snapshot before its first stream opens,
// and so that peers whose selectors it matches learn its addresses. A
// failure here is logged, not returned: the identity is already granted
// and persisted, and the connect path renders again if no policy exists.
func (s *Server) afterEnroll(ctx context.Context, id identity.WorkloadID, facts *innerwallv1.HostFacts) {
	if s.registry == nil || s.engine == nil {
		return
	}
	if facts != nil {
		if _, err := s.registry.RecordFacts(ctx, id, facts, s.now()); err != nil {
			s.log.Error("recording enrollment facts", "workload_id", id, "error", err)
		}
	}
	if _, err := s.engine.Render(ctx); err != nil {
		s.log.Error("rendering after enrollment", "workload_id", id, "error", err)
	}
}

// RenewCredential implements AgentService. The workload being renewed is
// whatever the interceptor derived from the connection credential, which
// may have expired within the renewal grace: renewal is the one call such
// a credential may make (ADR-0016 as amended). A late renewal is logged
// at WARN, naming the workload and how late it was, and recorded on the
// workload.
func (s *Server) RenewCredential(ctx context.Context, req *innerwallv1.RenewCredentialRequest) (*innerwallv1.RenewCredentialResponse, error) {
	id, ok := IdentityFromContext(ctx)
	if !ok {
		// Unreachable when the interceptor is installed; kept so a handler
		// registered without it fails closed rather than renewing nobody.
		return nil, status.Error(codes.Unauthenticated, "workload credential required")
	}
	notBefore, notAfter := credentialValidity(ctx)
	cred, err := s.enroll.Renew(ctx, id, notBefore, notAfter, req.GetCsrPem())
	if err != nil {
		if isRetired(err) {
			return nil, refuseRetired(s.log.With("workload_id", id), err, "renewal")
		}
		s.log.Info("renewal refused", "workload_id", id, "error", err)
		return nil, toStatus(err)
	}
	if cred.LateBy > 0 {
		s.log.Warn("credential renewed late, within the renewal grace", "workload_id", id, "serial", cred.Serial,
			"expired_at", notAfter, "late_by", cred.LateBy.Truncate(time.Second), "grace", s.enroll.Grace())
	} else {
		s.log.Info("credential renewed", "workload_id", id, "serial", cred.Serial)
	}
	return &innerwallv1.RenewCredentialResponse{
		CertificatePem: cred.CertificatePEM,
		CaBundlePem:    cred.BundlePEM,
	}, nil
}

// toStatus maps domain errors to gRPC status codes. Token failures are all
// Unauthenticated with a precise message: the caller minted the token and
// deserves to know why it no longer works, while an attacker guessing
// tokens learns nothing from "unknown" it did not already know.
func toStatus(err error) error {
	switch {
	case errors.Is(err, enroll.ErrTokenMalformed),
		errors.Is(err, enroll.ErrTokenUnknown),
		errors.Is(err, enroll.ErrTokenExpired),
		errors.Is(err, enroll.ErrTokenRevoked):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, enroll.ErrTokenLabelsInvalid):
		// The token authenticated; what it would assign cannot be.
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, enroll.ErrCredentialExpired), errors.Is(err, enroll.ErrCredentialNotYetValid):
		return status.Error(codes.Unauthenticated, err.Error())
	case errors.Is(err, enroll.ErrWorkloadUnknown), errors.Is(err, registry.ErrWorkloadUnknown):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, ca.ErrBadCSR):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, "enrollment failed")
	}
}
