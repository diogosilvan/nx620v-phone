// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost"
	"github.com/boa-z/vowifi-go/runtimehost/identity"
	"github.com/boa-z/vowifi-go/runtimehost/voiceclient"
	"github.com/boa-z/vowifi-go/runtimehost/voicehost"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/browsermedia"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/ims"
	engmedia "github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/media"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/usernet"
	"github.com/pion/rtp"
)

type memorySession struct {
	inbound chan []byte
	peer    *memorySession
	closed  chan struct{}
	once    sync.Once
}

func memorySessionPair() (*memorySession, *memorySession) {
	first := &memorySession{inbound: make(chan []byte, 128), closed: make(chan struct{})}
	second := &memorySession{inbound: make(chan []byte, 128), closed: make(chan struct{})}
	first.peer = second
	second.peer = first
	return first, second
}

func (session *memorySession) Send(ctx context.Context, packet []byte) error {
	copyOfPacket := append([]byte(nil), packet...)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-session.peer.closed:
		return usernet.ErrClosed
	case session.peer.inbound <- copyOfPacket:
		return nil
	}
}

func (session *memorySession) Receive(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-session.closed:
		return nil, usernet.ErrClosed
	case packet := <-session.inbound:
		return append([]byte(nil), packet...), nil
	}
}

func (session *memorySession) Close(context.Context) error {
	session.once.Do(func() { close(session.closed) })
	return nil
}

func openStackPair(t *testing.T) (*usernet.Stack, *usernet.Stack) {
	t.Helper()
	clientPackets, serverPackets := memorySessionPair()
	client, err := usernet.Open(context.Background(), clientPackets, usernet.Config{
		Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.1")},
		DNS:       []netip.Addr{netip.MustParseAddr("10.0.0.2")},
	})
	if err != nil {
		t.Fatal(err)
	}
	server, err := usernet.Open(context.Background(), serverPackets, usernet.Config{
		Addresses: []netip.Addr{netip.MustParseAddr("10.0.0.2")},
	})
	if err != nil {
		_ = client.Close(context.Background())
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = client.Close(ctx)
		_ = server.Close(ctx)
	})
	return client, server
}

// The real provider (API, media, SIP, RTP and codec); only the carrier is simulated.
type line struct {
	t     *testing.T
	stack *usernet.Stack
	reg   runtimehost.IMSRegistrationResult
	codec engmedia.Codec
}

func (l *line) Start(context.Context) (service.Runtime, error) { return l, nil }
func (l *line) Layers() service.Layers {
	ok := vowifiipc.LayerStatus{Condition: vowifiipc.LayerReady, Available: true, Code: "ready"}
	return service.Layers{Tunnel: ok, IMS: ok, Voice: ok, Messaging: ok}
}
func (l *line) Close(ctx context.Context) error { return l.reg.Close(ctx) }
func (l *line) StartMediaCall(ctx context.Context, r vowifiipc.StartCallRequest) (service.VoiceCall, error) {
	agent, err := ims.NewOutboundAgent(l.reg)
	if err != nil {
		return nil, err
	}
	call, result, err := ims.StartMediaCall(ctx, agent, l.stack, ims.MediaCallConfig{LocalRTP: "10.0.0.1:0", LocalRTCP: "10.0.0.1:0", Codec: l.codec, BufferMS: r.MediaBufferMS},
		voicehost.OutboundCallRequest{DeviceID: "test", CallID: r.CallID, Callee: r.Callee})
	if call == nil {
		if err == nil {
			err = &vowifiipc.OperationError{Kind: vowifiipc.ErrorRejected, Code: "call_rejected", Layer: "voice", Detail: result.Reason}
		}
		return nil, err
	}
	return call, err
}

type directory struct{ *browsermedia.Registry }

func (d directory) Lookup(id string) (service.BrowserMediaSession, bool) { return d.Session(id) }

type operator struct {
	mu      sync.Mutex
	methods []string
	to      string
	rtp     int
	late    int // audio sent after BYE
}

func first(h map[string][]string, k string) string {
	for n, v := range h {
		if strings.EqualFold(n, k) && len(v) > 0 {
			return v[0]
		}
	}
	return ""
}

// answer: "answers", "busy" or "rings" (never answers).
func simulate(t *testing.T, codec engmedia.Codec, answer string) (string, string, *operator) {
	client, server := openStackPair(t)
	sip, err := server.ListenPacket(context.Background(), "udp4", "10.0.0.2:5060")
	if err != nil {
		t.Fatal(err)
	}
	voice, err := server.ListenPacket(context.Background(), "udp4", "10.0.0.2:5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sip.Close(); voice.Close() })
	op := &operator{}
	sdp := "a=rtpmap:0 PCMU/8000\r\n"
	pt := "0"
	if codec == engmedia.CodecAMR {
		pt, sdp = "102", "a=rtpmap:102 AMR/8000/1\r\na=fmtp:102 octet-align=0;mode-set=0,2,4,7\r\n"
	} else if codec == engmedia.CodecAMRWB {
		pt, sdp = "104", "a=rtpmap:104 AMR-WB/16000/1\r\na=fmtp:104 octet-align=0;mode-set=2\r\n"
	}
	body := []byte("v=0\r\no=- 2 2 IN IP4 10.0.0.2\r\ns=-\r\nc=IN IP4 10.0.0.2\r\nt=0 0\r\nm=audio 5000 RTP/AVP " + pt + "\r\n" + sdp + "a=ptime:20\r\n")
	go func() {
		buffer := make([]byte, 65535)
		seen := map[string]bool{}
		var invite voiceclient.SIPIncomingRequest
		for {
			n, from, err := sip.ReadFrom(buffer)
			if err != nil {
				return
			}
			q, err := voiceclient.ParseSIPRequest(buffer[:n])
			if err != nil {
				continue
			}
			key := q.Method + first(q.Headers, "CSeq") + first(q.Headers, "Expires")
			op.mu.Lock()
			if !seen[key] {
				seen[key] = true
				op.methods = append(op.methods, q.Method)
			}
			op.mu.Unlock()
			send := func(q voiceclient.SIPIncomingRequest, code int, reason string, h map[string]string, b []byte) {
				if wire, err := voiceclient.BuildSIPResponseWire(q, code, reason, h, b); err == nil {
					_, _ = sip.WriteTo(wire, from)
				}
			}
			to := map[string]string{"To": first(q.Headers, "To") + ";tag=op", "Contact": "<sip:destino@10.0.0.2:5060>"}
			switch q.Method {
			case "ACK":
			case "REGISTER":
				send(q, 200, "OK", map[string]string{"P-Associated-URI": "<sip:user@ims.test>"}, nil)
			case "INVITE":
				invite = q
				op.mu.Lock()
				op.to = q.URI
				op.mu.Unlock()
				send(q, 180, "Ringing", to, nil)
				switch answer {
				case "busy":
					send(q, 486, "Busy Here", to, nil)
				case "answers", "slow":
					time.Sleep(150 * time.Millisecond)
					to["Content-Type"] = "application/sdp"
					send(q, 200, "OK", to, body)
				}
			case "CANCEL":
				send(q, 200, "OK", nil, nil)
				send(invite, 487, "Request Terminated", map[string]string{"To": first(invite.Headers, "To") + ";tag=op"}, nil)
			default:
				if q.Method == "BYE" && answer == "slow" {
					time.Sleep(200 * time.Millisecond)
					op.mu.Lock()
					before := op.rtp
					op.mu.Unlock()
					time.Sleep(1300 * time.Millisecond)
					op.mu.Lock()
					op.late = max(op.late, op.rtp-before)
					op.mu.Unlock()
				}
				send(q, 200, "OK", nil, nil)
			}
		}
	}()
	go func() { // send the coded audio back, like an echo on the line
		buffer := make([]byte, 2048)
		for {
			n, from, err := voice.ReadFrom(buffer)
			if err != nil {
				return
			}
			var packet rtp.Packet
			if packet.Unmarshal(buffer[:n]) != nil {
				continue
			}
			packet.SSRC = 77
			if wire, err := packet.Marshal(); err == nil {
				_, _ = voice.WriteTo(wire, from.(*net.UDPAddr))
				op.mu.Lock()
				op.rtp++
				op.mu.Unlock()
			}
		}
	}()
	registrar, err := ims.NewRegistrar(client, runtimehost.WireIMSRegistrar{Network: "udp4", ServerAddr: "10.0.0.2:5060", ContactHost: "10.0.0.1",
		Expires: 600, DisableRefresh: true, DisableKeepalive: true, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	reg, err := registrar.RegisterIMS(context.Background(), runtimehost.IMSRegistrationConfig{DeviceID: "test", TraceID: "test",
		Profile:  identity.Profile{IMSI: "001010123456789", MCC: "001", MNC: "01"},
		Prepared: &identity.PreparedSession{IMSIdentity: identity.IMSIdentityResolution{IMPI: "user@ims.test", IMPU: "sip:user@ims.test", Domain: "ims.test"}}})
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("k", 48)
	registry, err := browsermedia.NewRegistry(token, 0)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := service.NewBackendWithMediaStore("test", "native", "g1", &line{t, client, reg, codec}, service.NewMemoryOperationStore(), directory{registry}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	api, err := vowifiipc.NewAPI(backend, token, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/media/", registry)
	mux.Handle("/", api)
	web := httptest.NewServer(mux)
	t.Cleanup(web.Close)
	return web.URL, token, op
}
