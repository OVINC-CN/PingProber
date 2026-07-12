package prober

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OVINC-CN/PingProber/internal/logging"
	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
	"golang.org/x/net/ipv6"
)

const (
	ipv4Family   = 4
	ipv6Family   = 6
	ipv4Protocol = 1
	ipv6Protocol = 58
	nonceSize    = 16
)

var (
	// ErrTimeout indicates that no valid echo reply arrived before the deadline.
	ErrTimeout = errors.New("icmp probe timed out")
	// ErrClosed indicates that the engine is shutting down or already closed.
	ErrClosed = errors.New("icmp engine is closed")
)

type pendingKey struct {
	family int
	seq    int
}

type probeResult struct {
	rtt time.Duration
	err error
}

type pendingProbe struct {
	target netip.Addr
	nonce  [nonceSize]byte
	sentAt time.Time
	result chan probeResult
}

type familyConn struct {
	family   int
	protocol int
	conn     *icmp.PacketConn
}

// Engine owns one shared raw ICMP socket per configured address family and
// dispatches replies to the matching in-flight probe.
type Engine struct {
	id  int
	seq atomic.Uint32

	v4 *familyConn
	v6 *familyConn

	pendingMu sync.Mutex
	pending   map[pendingKey]*pendingProbe

	errors    chan error
	closed    atomic.Bool
	closeOnce sync.Once
	readers   sync.WaitGroup
}

// Open opens the raw sockets required by the configured targets. The caller
// must grant the process CAP_NET_RAW (or equivalent root privileges).
func Open(targets []netip.Addr, logger logging.Logger) (*Engine, error) {
	needV4, needV6 := requiredFamilies(targets)
	engine := &Engine{
		id:      os.Getpid() & 0xffff,
		pending: make(map[pendingKey]*pendingProbe),
		errors:  make(chan error, 2),
	}

	if needV4 {
		conn, err := icmp.ListenPacket("ip4:icmp", "0.0.0.0")
		if err != nil {
			return nil, fmt.Errorf("open shared IPv4 ICMP socket: %w", err)
		}
		var filter ipv4.ICMPFilter
		filter.SetAll(true)
		filter.Accept(ipv4.ICMPTypeEchoReply)
		if err := conn.IPv4PacketConn().SetICMPFilter(&filter); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("configure IPv4 ICMP filter: %w", err)
		}
		engine.v4 = &familyConn{family: ipv4Family, protocol: ipv4Protocol, conn: conn}
		logger.Infof("opened shared IPv4 ICMP socket")
	}

	if needV6 {
		conn, err := icmp.ListenPacket("ip6:ipv6-icmp", "::")
		if err != nil {
			if engine.v4 != nil {
				_ = engine.v4.conn.Close()
			}
			return nil, fmt.Errorf("open shared IPv6 ICMP socket: %w", err)
		}
		var filter ipv6.ICMPFilter
		filter.SetAll(true)
		filter.Accept(ipv6.ICMPTypeEchoReply)
		if err := conn.IPv6PacketConn().SetICMPFilter(&filter); err != nil {
			_ = conn.Close()
			if engine.v4 != nil {
				_ = engine.v4.conn.Close()
			}
			return nil, fmt.Errorf("configure IPv6 ICMP filter: %w", err)
		}
		engine.v6 = &familyConn{family: ipv6Family, protocol: ipv6Protocol, conn: conn}
		logger.Infof("opened shared IPv6 ICMP socket")
	}

	engine.startReader(engine.v4)
	engine.startReader(engine.v6)
	return engine, nil
}

func requiredFamilies(targets []netip.Addr) (bool, bool) {
	var needV4, needV6 bool
	for _, target := range targets {
		if target.Is4() {
			needV4 = true
		} else {
			needV6 = true
		}
	}
	return needV4, needV6
}

func (e *Engine) startReader(family *familyConn) {
	if family == nil {
		return
	}
	e.readers.Add(1)
	go func() {
		defer e.readers.Done()
		if err := e.readLoop(family); err != nil && !e.closed.Load() {
			select {
			case e.errors <- err:
			default:
			}
		}
	}()
}

// Probe sends one echo request and waits for the matching reply.
func (e *Engine) Probe(ctx context.Context, target netip.Addr, timeout time.Duration) (time.Duration, error) {
	if e.closed.Load() {
		return 0, ErrClosed
	}

	family, err := e.familyFor(target)
	if err != nil {
		return 0, err
	}

	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, fmt.Errorf("generate probe nonce: %w", err)
	}

	key, pending, err := e.registerPending(family.family, target, nonce)
	if err != nil {
		return 0, err
	}

	message := icmp.Message{
		Type: echoRequestType(family.family),
		Code: 0,
		Body: &icmp.Echo{
			ID:   e.id,
			Seq:  key.seq,
			Data: nonce[:],
		},
	}
	data, err := message.Marshal(nil)
	if err != nil {
		e.unregisterPending(key, pending)
		return 0, fmt.Errorf("marshal ICMP request for %s: %w", target, err)
	}

	if err := e.markPendingSent(key, pending); err != nil {
		return 0, err
	}
	if _, err := family.conn.WriteTo(data, ipAddr(target)); err != nil {
		e.unregisterPending(key, pending)
		return 0, fmt.Errorf("send ICMP request to %s: %w", target, err)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		e.unregisterPending(key, pending)
		return 0, ctx.Err()
	case <-timer.C:
		e.unregisterPending(key, pending)
		return 0, ErrTimeout
	case result := <-pending.result:
		return result.rtt, result.err
	}
}

func (e *Engine) registerPending(family int, target netip.Addr, nonce [nonceSize]byte) (pendingKey, *pendingProbe, error) {
	e.pendingMu.Lock()
	defer e.pendingMu.Unlock()

	if e.closed.Load() {
		return pendingKey{}, nil, ErrClosed
	}
	for range 1 << 16 {
		key := pendingKey{family: family, seq: int(e.seq.Add(1) & 0xffff)}
		if _, exists := e.pending[key]; exists {
			continue
		}
		pending := &pendingProbe{
			target: target,
			nonce:  nonce,
			result: make(chan probeResult, 1),
		}
		e.pending[key] = pending
		return key, pending, nil
	}
	return pendingKey{}, nil, errors.New("all ICMP sequence numbers are in use")
}

func (e *Engine) markPendingSent(key pendingKey, pending *pendingProbe) error {
	e.pendingMu.Lock()
	defer e.pendingMu.Unlock()
	current, exists := e.pending[key]
	if !exists || current != pending {
		return ErrClosed
	}
	pending.sentAt = time.Now()
	return nil
}

func (e *Engine) unregisterPending(key pendingKey, pending *pendingProbe) {
	e.pendingMu.Lock()
	defer e.pendingMu.Unlock()
	if current, exists := e.pending[key]; exists && current == pending {
		delete(e.pending, key)
	}
}

func (e *Engine) familyFor(target netip.Addr) (*familyConn, error) {
	if target.Is4() {
		if e.v4 == nil {
			return nil, errors.New("ipv4 ICMP socket is not open")
		}
		return e.v4, nil
	}
	if e.v6 == nil {
		return nil, errors.New("ipv6 ICMP socket is not open")
	}
	return e.v6, nil
}

func echoRequestType(family int) icmp.Type {
	if family == ipv4Family {
		return ipv4.ICMPTypeEcho
	}
	return ipv6.ICMPTypeEchoRequest
}

func echoReplyType(family int) icmp.Type {
	if family == ipv4Family {
		return ipv4.ICMPTypeEchoReply
	}
	return ipv6.ICMPTypeEchoReply
}

func ipAddr(addr netip.Addr) *net.IPAddr {
	return &net.IPAddr{
		IP:   net.IP(addr.AsSlice()),
		Zone: addr.Zone(),
	}
}

func (e *Engine) readLoop(family *familyConn) error {
	buffer := make([]byte, 1500)
	for {
		count, peer, err := family.conn.ReadFrom(buffer)
		if err != nil {
			if e.closed.Load() || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return fmt.Errorf("read IPv%d ICMP reply: %w", family.family, err)
		}
		e.handlePacket(family, buffer[:count], peer)
	}
}

func (e *Engine) handlePacket(family *familyConn, data []byte, peer net.Addr) {
	message, err := icmp.ParseMessage(family.protocol, data)
	if err != nil || message.Type != echoReplyType(family.family) {
		return
	}

	echo, ok := message.Body.(*icmp.Echo)
	if !ok || echo.ID != e.id || len(echo.Data) != nonceSize {
		return
	}
	peerAddr, ok := addressFromNet(peer)
	if !ok {
		return
	}

	key := pendingKey{family: family.family, seq: echo.Seq}
	e.pendingMu.Lock()
	pending, exists := e.pending[key]
	if !exists || pending.target != peerAddr || !bytes.Equal(pending.nonce[:], echo.Data) {
		e.pendingMu.Unlock()
		return
	}
	delete(e.pending, key)
	e.pendingMu.Unlock()

	result := probeResult{rtt: time.Since(pending.sentAt)}
	select {
	case pending.result <- result:
	default:
	}
}

func addressFromNet(address net.Addr) (netip.Addr, bool) {
	var ip net.IP
	var zone string
	switch value := address.(type) {
	case *net.IPAddr:
		ip, zone = value.IP, value.Zone
	case *net.UDPAddr:
		ip, zone = value.IP, value.Zone
	default:
		return netip.Addr{}, false
	}

	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return netip.Addr{}, false
	}
	addr = addr.Unmap()
	if zone != "" && addr.Is6() {
		addr = addr.WithZone(zone)
	}
	return addr, true
}

// Errors reports unrecoverable socket reader failures.
func (e *Engine) Errors() <-chan error {
	return e.errors
}

// Close releases sockets and wakes all pending probes.
func (e *Engine) Close() error {
	var closeErr error
	e.closeOnce.Do(func() {
		e.closed.Store(true)

		var errs []error
		if e.v4 != nil {
			if err := e.v4.conn.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close IPv4 ICMP socket: %w", err))
			}
		}
		if e.v6 != nil {
			if err := e.v6.conn.Close(); err != nil {
				errs = append(errs, fmt.Errorf("close IPv6 ICMP socket: %w", err))
			}
		}

		e.pendingMu.Lock()
		for key, pending := range e.pending {
			delete(e.pending, key)
			select {
			case pending.result <- probeResult{err: ErrClosed}:
			default:
			}
		}
		e.pendingMu.Unlock()

		e.readers.Wait()
		closeErr = errors.Join(errs...)
	})
	return closeErr
}
