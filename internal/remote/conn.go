package remote

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding/gzip"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/ocman/ocman/internal/remote/proto"
)

// Health is a RemoteConn's connection state (architecture Data Model).
type Health string

const (
	HealthConnecting   Health = "connecting"
	HealthConnected    Health = "connected"
	HealthOffline      Health = "offline"
	HealthAuthFailed   Health = "auth-failed"
	HealthIncompatible Health = "incompatible-version"
	// HealthDuplicateID means the remote handshook with an instance ID
	// another connected remote already claims. The connection is usable
	// but unaddressable — the compound platform id and router key would
	// collide — so its adapters are never published. Without a distinct
	// health state the Settings page would show a healthy remote that
	// silently has no sessions and never works.
	HealthDuplicateID Health = "duplicate-identity"
)

// compressHeader is sent by Hello on remotes that register gRPC gzip
// decompression so mixed-version hubs never send compressed requests to an
// older remote that cannot decode them.
const compressHeader = "x-ocman-compress"

// RemoteConn owns one long-lived gRPC client connection to a remote
// ocman: dial, Hello handshake, health state, and the typed client.
// Commands are unary RPCs and event/project updates are server-streams
// over the same HTTP/2 connection (AD-4).
//
// It is shared by remotePlatform and remoteHost.
type RemoteConn struct {
	address string
	token   string

	mu                  sync.RWMutex
	conn                *grpc.ClientConn
	client              pb.OcmanClient
	health              Health
	remoteID            string
	hostname            string
	protocolVersion     int
	lastSeen            time.Time
	platforms           []string
	connectionPlatforms []ConnectionPlatformMetadata
	supportsGzip        atomic.Bool
}

// NewRemoteConn creates a RemoteConn for the given address and token.
// It does not dial; call Connect.
func NewRemoteConn(address, token string) *RemoteConn {
	return &RemoteConn{address: address, token: token, health: HealthConnecting}
}

// useTLS reports whether the configured address requests TLS.
func (c *RemoteConn) useTLS() bool {
	a := strings.ToLower(c.address)
	return strings.HasPrefix(a, "grpcs://") || strings.HasPrefix(a, "https://")
}

// trustedOverlay reports whether the address explicitly opts into
// plaintext gRPC on a private network.
func (c *RemoteConn) trustedOverlay() bool {
	return strings.HasPrefix(strings.ToLower(c.address), "grpc://")
}

// dialTarget strips a scheme prefix from the configured address for the
// gRPC dialer, which wants a bare host:port.
func dialTarget(address string) string {
	for _, p := range []string{"grpcs://", "grpc://", "https://", "http://"} {
		if strings.HasPrefix(strings.ToLower(address), p) {
			return address[len(p):]
		}
	}
	return address
}

// Connect dials the remote, runs Hello, and sets health accordingly.
// Returns an error on dial/handshake failure; health reflects the cause. The
// error leaves out the address, because it is logged and logs get shared.
func (c *RemoteConn) Connect(ctx context.Context) error {
	// A redial of an incompatible remote usually finds the same version, so
	// keep showing the reason until the handshake says otherwise.
	if c.Health() != HealthIncompatible {
		c.setHealth(HealthConnecting)
	}
	if !c.useTLS() && !c.trustedOverlay() {
		c.setHealth(HealthOffline)
		return errors.New("remote: address requires grpcs:// or explicit grpc:// trusted overlay")
	}

	// Drop any previous transport before redialing (reconnect path) so
	// we don't leak the old grpc.ClientConn.
	c.mu.Lock()
	old := c.conn
	c.conn = nil
	c.client = nil
	c.mu.Unlock()
	if old != nil {
		old.Close()
	}

	c.supportsGzip.Store(false)
	transport := insecure.NewCredentials()
	if c.useTLS() {
		transport = credentials.NewTLS(nil)
	}
	conn, err := grpc.NewClient(
		dialTarget(c.address),
		grpc.WithTransportCredentials(transport),
		grpc.WithPerRPCCredentials(bearerCreds{token: c.token, requireTLS: c.useTLS()}),
		grpc.WithStatsHandler(clientTracing()),
		grpc.WithChainStreamInterceptor(requestIDStreamClient),
		grpc.WithChainUnaryInterceptor(requestIDUnaryClient, func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			if c.supportsGzip.Load() {
				opts = append(opts, grpc.UseCompressor(gzip.Name))
			}
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
	)
	if err != nil {
		c.setHealth(HealthOffline)
		return fmt.Errorf("remote: dial: %w", err)
	}

	client := pb.NewOcmanClient(conn)
	var helloHeader metadata.MD
	hello, err := client.Hello(ctx, &pb.HelloReq{ProtocolVersion: ProtocolVersion}, grpc.Header(&helloHeader))
	if err != nil {
		conn.Close()
		c.setHealth(classifyHandshakeError(err))
		return fmt.Errorf("remote: hello: %w", err)
	}
	if !protocolCompatible(hello.ProtocolVersion) {
		conn.Close()
		c.setHealth(HealthIncompatible)
		return fmt.Errorf("remote: incompatible protocol version %d (hub requires %d); upgrade ocman on both machines", hello.ProtocolVersion, ProtocolVersion)
	}
	c.supportsGzip.Store(slices.Contains(helloHeader.Get(compressHeader), gzip.Name))
	metadata, err := loadConnectionPlatforms(ctx, client, hello.Platforms)
	if err == nil && c.RemoteID() == hello.InstanceId {
		err = validateConnectionSourceContinuity(c.ConnectionPlatforms(), metadata)
	}
	if err != nil {
		conn.Close()
		c.setHealth(classifyHandshakeError(err))
		return fmt.Errorf("remote connection metadata: %w", err)
	}

	c.mu.Lock()
	c.conn = conn
	c.client = client
	c.health = HealthConnected
	c.remoteID = hello.InstanceId
	c.hostname = hello.Hostname
	c.protocolVersion = int(hello.ProtocolVersion)
	c.platforms = hello.Platforms
	c.connectionPlatforms = metadata
	c.lastSeen = time.Now()
	c.mu.Unlock()
	return nil
}

// Platforms returns only the advertised owner-local base IDs. Protocol v8 no
// longer needs the legacy empty-Hello fallback that invented an OpenCode owner.
func (c *RemoteConn) Platforms() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return append([]string(nil), c.platforms...)
}

// healthPingInterval is how often WaitForDrop probes a connected remote
// with a Hello to detect a restart. A restarted remote returns a new
// instance ID (or an error), both of which mean "reconnect".
var healthPingInterval = 5 * time.Second

// WaitForDrop blocks until the remote is no longer reachable at the same
// identity — a periodic Hello probe fails or reports a different instance
// ID (a restart) — or ctx is cancelled. A lazily-idle grpc channel can look
// "not Ready" without being down, so the active probe is the authoritative
// signal. A probe the owner answered too slowly, or whose metadata read it
// failed, ends the connection only when the next one goes wrong too.
//
// After this returns the caller must re-run Connect to re-learn the
// (possibly changed) instance ID rather than trusting the channel.
func (c *RemoteConn) WaitForDrop(ctx context.Context) {
	c.mu.RLock()
	conn := c.conn
	client := c.client
	wantID := c.remoteID
	wantPlatforms := append([]string(nil), c.platforms...)
	c.mu.RUnlock()
	if conn == nil || client == nil {
		return
	}

	ticker := time.NewTicker(healthPingInterval)
	defer ticker.Stop()
	missed := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			hello, err := client.Hello(pctx, &pb.HelloReq{ProtocolVersion: ProtocolVersion})
			if err != nil {
				cancel()
				if !missed && ctx.Err() == nil && status.Code(err) == codes.DeadlineExceeded {
					missed = true
					continue
				}
				c.markMetadataOffline(conn)
				return
			}
			if !protocolCompatible(hello.ProtocolVersion) {
				cancel()
				c.setHealth(HealthIncompatible)
				return
			}
			if hello.InstanceId != wantID || !slices.Equal(hello.Platforms, wantPlatforms) {
				cancel()
				// Remote restarted with a new identity.
				return
			}
			err = c.refreshConnectionMetadata(pctx, conn, client, wantID, wantPlatforms)
			cancel()
			if err != nil {
				if !missed && ctx.Err() == nil && ownerReplied(err) {
					missed = true
					continue
				}
				c.markMetadataOffline(conn)
				return
			}
			missed = false
		}
	}
}

// Close tears down the connection.
func (c *RemoteConn) Close() {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.client = nil
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

// Client returns the typed gRPC client, or nil if not connected.
func (c *RemoteConn) Client() pb.OcmanClient {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.client
}

// Health returns the current health state.
func (c *RemoteConn) Health() Health {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.health
}

// RemoteID returns the learned instance ID (empty until Hello succeeds).
func (c *RemoteConn) RemoteID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.remoteID
}

// Hostname returns the remote's reported hostname.
func (c *RemoteConn) Hostname() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.hostname
}

// ProtocolVersion returns the remote's reported protocol version.
func (c *RemoteConn) ProtocolVersion() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.protocolVersion
}

// LastSeen returns the time of the last successful contact.
func (c *RemoteConn) LastSeen() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.lastSeen
}

// markSeen updates lastSeen and ensures health is connected after a
// successful RPC.
func (c *RemoteConn) markSeen() {
	c.mu.Lock()
	c.lastSeen = time.Now()
	if c.health == HealthOffline {
		c.health = HealthConnected
	}
	c.mu.Unlock()
}

// markOffline transitions to offline after a transport error.
func (c *RemoteConn) markOffline() {
	c.setHealth(HealthOffline)
}

func (c *RemoteConn) setHealth(h Health) {
	c.mu.Lock()
	c.health = h
	c.mu.Unlock()
}

// protocolCompatible reports whether a remote's protocol version is in
// the hub's supported range. v1 requires an exact match (AD-12).
func protocolCompatible(v int32) bool { return v == ProtocolVersion }

// classifyHandshakeError maps a Hello error to a health state: an
// Unauthenticated code means a bad token; anything else is treated as a
// transport/offline condition.
func classifyHandshakeError(err error) Health {
	if codeIsUnauthenticated(err) {
		return HealthAuthFailed
	}
	return HealthOffline
}
