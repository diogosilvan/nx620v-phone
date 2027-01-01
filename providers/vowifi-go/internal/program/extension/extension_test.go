// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/browsermedia"
	engmedia "github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/media"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
	"github.com/pion/rtp"
	"github.com/zaf/g711"
)

const secret = "test-password-123"

var serial atomic.Int64

// phone is a minimal SIP phone in plain text: it does not use the extension's SIP library.
type phone struct {
	t      *testing.T
	sip    *net.UDPConn
	rtp    *net.UDPConn
	server string
	codec  string
	cseq   int
	msgs   chan string

	mu    sync.Mutex
	heard []int16
	got   int
}

func newPhone(t *testing.T, server, codec string) *phone {
	open := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	p := &phone{t: t, sip: open(), rtp: open(), server: server, codec: codec, msgs: make(chan string, 50)}
	go func() {
		buffer := make([]byte, 65535)
		for {
			n, _, err := p.sip.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			m := string(buffer[:n])
			// A refused INVITE needs an ACK in the same transaction (RFC 3261, 17.1.1.3).
			if strings.HasPrefix(m, "SIP/2.0 ") && m[8] >= '3' && strings.HasSuffix(field(m, "CSeq"), "INVITE") {
				p.write(fmt.Sprintf("ACK sip:x@%s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %s ACK\r\nContent-Length: 0\r\n\r\n",
					p.server, field(m, "Via"), field(m, "From"), field(m, "To"), field(m, "Call-ID"), strings.Fields(field(m, "CSeq"))[0]))
			}
			p.msgs <- m
		}
	}()
	return p
}

func field(msg, name string) string {
	m := regexp.MustCompile(`(?im)^` + name + `:\s*(.*?)\r?$`).FindStringSubmatch(msg)
	if m == nil {
		return ""
	}
	return m[1]
}

func (p *phone) write(msg string) {
	to, _ := net.ResolveUDPAddr("udp4", p.server)
	_, _ = p.sip.WriteToUDP([]byte(msg), to)
}

// next waits for the next message whose first line contains the text.
func (p *phone) next(want string) string {
	p.t.Helper()
	limit := time.After(12 * time.Second)
	for {
		select {
		case m := <-p.msgs:
			line, _, _ := strings.Cut(m, "\r\n")
			if strings.Contains(line, want) {
				return m
			}
			if !strings.Contains(line, " 100 ") && !strings.Contains(line, " 180 ") {
				p.t.Logf("ignored: %s", line)
			}
		case <-limit:
			p.t.Fatalf("%q did not arrive", want)
		}
	}
}

func (p *phone) request(method, uri, callID, toTag, extra, body string) string {
	p.cseq++
	to := "<" + uri + ">"
	if method == "REGISTER" {
		to = "<sip:home@pbx>"
	}
	if toTag != "" {
		to += ";tag=" + toTag
	}
	return fmt.Sprintf("%s %s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bK%d-%s;rport\r\nMax-Forwards: 70\r\nFrom: <sip:home@pbx>;tag=tel\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d %s\r\nContact: <sip:home@%s>\r\n%sContent-Length: %d\r\n\r\n%s",
		method, uri, p.sip.LocalAddr(), serial.Add(1), method, to, callID, p.cseq, method, p.sip.LocalAddr(), extra, len(body), body)
}

func (p *phone) auth(challenge, method, uri, password string) string {
	nonce := regexp.MustCompile(`nonce="([^"]+)"`).FindStringSubmatch(challenge)[1]
	ha1, ha2 := md5hex("home:mdd-sip:"+password), md5hex(method+":"+uri)
	return fmt.Sprintf("Authorization: Digest username=\"home\", realm=\"mdd-sip\", nonce=\"%s\", uri=\"%s\", response=\"%s\", algorithm=MD5, qop=auth, nc=00000001, cnonce=\"abc\"\r\n",
		nonce, uri, md5hex(ha1+":"+nonce+":00000001:abc:auth:"+ha2))
}

func (p *phone) register(password string) string {
	uri := "sip:" + p.server
	p.write(p.request("REGISTER", uri, "reg", "", "Expires: 3600\r\n", ""))
	c := p.next(" 401 ")
	p.write(p.request("REGISTER", uri, "reg", "", "Expires: 3600\r\n"+p.auth(c, "REGISTER", uri, password), ""))
	return p.next("SIP/2.0 ")
}

func (p *phone) sdp(direction string) string {
	pt := map[string]int{"G722": 9, "PCMA": 8, "PCMU": 0}[p.codec]
	return fmt.Sprintf("v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nc=IN IP4 127.0.0.1\r\nt=0 0\r\nm=audio %d RTP/AVP 110 %d 96\r\na=rtpmap:110 opus/48000/2\r\na=rtpmap:96 telephone-event/8000\r\na=%s\r\n",
		p.rtp.LocalAddr().(*net.UDPAddr).Port, pt, direction)
}

// speak sends a tone and keeps what comes back.
func (p *phone) speak(ctx context.Context, remote string, hz float64) {
	port := regexp.MustCompile(`m=audio (\d+)`).FindStringSubmatch(remote)[1]
	to, _ := net.ResolveUDPAddr("udp4", "127.0.0.1:"+port)
	rate, pt := 8000, uint8(8)
	if p.codec == "G722" {
		rate, pt = 16000, 9
	} else if p.codec == "PCMU" {
		pt = 0
	}
	enc, dec := newG722Encoder(), newG722Decoder()
	go func() {
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for n := 0; ; n++ {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			pcm := make([]int16, rate/50)
			raw := make([]byte, len(pcm)*2)
			for i := range pcm {
				pcm[i] = int16(8000 * math.Sin(2*math.Pi*hz*float64(n*len(pcm)+i)/float64(rate)))
				binary.LittleEndian.PutUint16(raw[i*2:], uint16(pcm[i]))
			}
			payload := enc.Encode(pcm)
			if p.codec == "PCMA" {
				payload = g711.EncodeAlaw(raw)
			} else if p.codec == "PCMU" {
				payload = g711.EncodeUlaw(raw)
			}
			wire, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: pt, SequenceNumber: uint16(n), Timestamp: uint32(n * 160), SSRC: 5}, Payload: payload}).Marshal()
			_, _ = p.rtp.WriteToUDP(wire, to)
		}
	}()
	go func() {
		buffer := make([]byte, 2048)
		for {
			n, _, err := p.rtp.ReadFromUDP(buffer)
			if err != nil {
				return
			}
			var q rtp.Packet
			if q.Unmarshal(buffer[:n]) != nil || q.PayloadType != pt {
				continue
			}
			var pcm []int16
			if p.codec == "G722" {
				pcm = dec.Decode(q.Payload)
			} else {
				raw := g711.DecodeAlaw(q.Payload)
				if p.codec == "PCMU" {
					raw = g711.DecodeUlaw(q.Payload)
				}
				for i := 0; i < len(raw); i += 2 {
					pcm = append(pcm, int16(binary.LittleEndian.Uint16(raw[i:])))
				}
			}
			p.mu.Lock()
			p.got++
			p.heard = append(p.heard, pcm...)
			p.mu.Unlock()
		}
	}()
}

// tone tells how much of the received sound is at one frequency, in 20 ms blocks of the last part.
func (p *phone) tone(hz float64) float64 {
	rate := 8000.0
	if p.codec == "G722" {
		rate = 16000
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	size := int(rate) / 50
	sum, n := 0.0, 0
	for at := max(0, len(p.heard)-50*size); at+size <= len(p.heard); at += size {
		var re, im, total float64
		for i, s := range p.heard[at : at+size] {
			re += float64(s) * math.Cos(2*math.Pi*hz*float64(i)/rate)
			im += float64(s) * math.Sin(2*math.Pi*hz*float64(i)/rate)
			total += float64(s) * float64(s)
		}
		if total > 0 {
			sum += 2 * (re*re + im*im) / (total * float64(size))
		}
		n++
	}
	return sum / float64(max(n, 1))
}

func startRamal(t *testing.T, engine, token string, options ...func(*config)) string {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := config{Listen: "127.0.0.1:0", User: "home", Password: secret, Engine: engine, Token: token, Register: true, AreaCode: "11"}
	for _, o := range options {
		o(&cfg)
	}
	s, err := newServer(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.watch(); close(done) }()
	t.Cleanup(func() { cancel(); <-done; s.close() })
	for range 100 {
		if status, err := s.engine.Status(ctx); err == nil && status.Runtime.Condition == vowifiipc.RuntimeRunning {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Sprintf("127.0.0.1:%d", s.laddr.Port)
}

func (p *phone) dial(number string) (callID, uri string) {
	p.cseq += 10
	callID, uri = fmt.Sprintf("c%d", serial.Add(1)), "sip:"+number+"@"+p.server
	p.write(p.request("INVITE", uri, callID, "", "Content-Type: application/sdp\r\n", p.sdp("sendrecv")))
	c := p.next(" 401 ")
	for field(c, "Call-ID") != callID { // retransmission from an earlier call
		c = p.next(" 401 ")
	}
	p.write(p.request("INVITE", uri, callID, "", "Content-Type: application/sdp\r\n"+p.auth(c, "INVITE", uri, secret), p.sdp("sendrecv")))
	return
}

var toTag = regexp.MustCompile(`;tag=([^;\s]+)`)

func TestOutgoingCall(t *testing.T) {
	for _, c := range []struct {
		line  engmedia.Codec
		phone string
		hz    float64
	}{{engmedia.CodecPCMU, "PCMA", 1000}, {engmedia.CodecPCMU, "PCMU", 1000}, {engmedia.CodecPCMU, "G722", 1000},
		{engmedia.CodecAMR, "G722", 1000}, {engmedia.CodecAMRWB, "PCMA", 1000}, {engmedia.CodecAMRWB, "G722", 5500}} {
		t.Run(string(c.line)+"-"+c.phone, func(t *testing.T) {
			if !engmedia.CodecSupported(c.line) {
				t.Skip("codec not in this build")
			}
			t.Parallel()
			url, token, op := simulate(t, c.line, "answers")
			p := newPhone(t, startRamal(t, url, token), c.phone)
			id, uri := p.dial("987654321") // no area code: completed with 11
			ok := p.next(" 200 ")
			tag := toTag.FindStringSubmatch(field(ok, "To"))[1]
			p.write(p.request("ACK", uri, id, tag, "", ""))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			p.speak(ctx, ok, c.hz)
			time.Sleep(3 * time.Second)
			// One digit over RTP, repeated in 5 packets as RFC 4733 says, and one over INFO.
			port := regexp.MustCompile(`m=audio (\d+)`).FindStringSubmatch(ok)[1]
			at, _ := net.ResolveUDPAddr("udp4", "127.0.0.1:"+port)
			for n := range 5 {
				wire, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: 96, SequenceNumber: uint16(9000 + n), Timestamp: 777, SSRC: 5}, Payload: []byte{5, 0x0a, 0, byte(n * 40)}}).Marshal()
				_, _ = p.rtp.WriteToUDP(wire, at)
			}
			time.Sleep(400 * time.Millisecond)
			p.write(p.request("INFO", uri, id, tag, "Content-Type: application/dtmf-relay\r\n", "Signal=#\r\nDuration=160\r\n"))
			p.next(" 200 ")
			// Hold and resume in the middle of the call.
			p.write(p.request("INVITE", uri, id, tag, "Content-Type: application/sdp\r\n", p.sdp("sendonly")))
			held := p.next(" 200 ")
			p.write(p.request("ACK", uri, id, tag, "", ""))
			if !strings.Contains(held, "a=recvonly") {
				t.Errorf("hold answered without recvonly:\n%s", held)
			}
			p.write(p.request("INVITE", uri, id, tag, "Content-Type: application/sdp\r\n", p.sdp("sendrecv")))
			p.next(" 200 ")
			p.write(p.request("ACK", uri, id, tag, "", ""))
			time.Sleep(1500 * time.Millisecond)
			share := p.tone(c.hz)
			p.mu.Lock()
			got := p.got
			p.mu.Unlock()
			p.write(p.request("BYE", uri, id, tag, "", ""))
			p.next(" 200 ")
			time.Sleep(500 * time.Millisecond)
			op.mu.Lock()
			methods, to := strings.Join(op.methods, " "), op.to
			op.mu.Unlock()
			t.Logf("%.0f Hz tone: %.0f%% of the sound; %d packets; the carrier saw %s", c.hz, share*100, got, methods)
			if n := strings.Count(methods, "INFO"); n != 2 {
				t.Errorf("the carrier received %d digits, want 2", n)
			}
			if share < 0.7 || got < 150 || !strings.Contains(methods, "INVITE") || !strings.Contains(methods, "BYE") || !strings.Contains(to, "+5511987654321") {
				t.Errorf("incomplete call (right destination=%t)", strings.Contains(to, "+5511987654321"))
			}
		})
	}
}

func TestOutgoingFailures(t *testing.T) {
	t.Run("busy", func(t *testing.T) {
		t.Parallel()
		url, token, _ := simulate(t, engmedia.CodecPCMU, "busy")
		p := newPhone(t, startRamal(t, url, token), "PCMA")
		p.dial("11987654321")
		if m := p.next("SIP/2.0 4"); !strings.Contains(m, " 486 ") {
			t.Error(m)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		url, token, op := simulate(t, engmedia.CodecPCMU, "rings")
		p := newPhone(t, startRamal(t, url, token), "PCMA")
		p.cseq += 10
		id, uri := "canc", "sip:11987654321@"+p.server
		p.write(p.request("INVITE", uri, id, "", "Content-Type: application/sdp\r\n", p.sdp("sendrecv")))
		c := p.next(" 401 ")
		invite := p.request("INVITE", uri, id, "", "Content-Type: application/sdp\r\n"+p.auth(c, "INVITE", uri, secret), p.sdp("sendrecv"))
		p.write(invite)
		p.next(" 180 ")
		time.Sleep(1500 * time.Millisecond)
		p.write(fmt.Sprintf("CANCEL %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d CANCEL\r\nContent-Length: 0\r\n\r\n",
			uri, field(invite, "Via"), field(invite, "From"), field(invite, "To"), id, p.cseq))
		p.next(" 487 ")
		time.Sleep(800 * time.Millisecond)
		op.mu.Lock()
		defer op.mu.Unlock()
		if m := strings.Join(op.methods, " "); !strings.Contains(m, "CANCEL") {
			t.Errorf("the carrier was not told: %s", m)
		}
	})
	t.Run("refusals", func(t *testing.T) {
		t.Parallel()
		url, token, op := simulate(t, engmedia.CodecPCMU, "answers")
		p := newPhone(t, startRamal(t, url, token), "PCMA")
		for _, n := range []string{"190", "192", "08001234567", "+14155550100", "0900123456"} {
			p.dial(n)
			p.next(" 403 ")
		}
		p.write(strings.Replace(p.request("BYE", "sip:x@"+p.server, "nada", "x", "", ""), "tag=tel", "tag=z", 1))
		p.next(" 481 ")
		if m := p.register("wrong password"); !strings.Contains(m, " 401 ") {
			t.Error("accepted a wrong password")
		}
		op.mu.Lock()
		defer op.mu.Unlock()
		if strings.Contains(strings.Join(op.methods, " "), "INVITE") {
			t.Error("dialed a refused number")
		}
	})
}

func inboxEngine(t *testing.T, i *inbox) (string, string) { return lineEngine(t, i) }

func lineEngine(t *testing.T, i service.Factory) (string, string) {
	token := strings.Repeat("k", 48)
	registry, _ := browsermedia.NewRegistry(token, 0)
	backend, err := service.NewBackendWithMediaStore("test", "native", "g1", i, service.NewMemoryOperationStore(), directory{registry}, 10*time.Second)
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
	return web.URL, token
}

func (p *phone) answer(invite string, code, body string) {
	extra := ""
	if body != "" {
		extra = "Content-Type: application/sdp\r\n"
	}
	p.write(fmt.Sprintf("SIP/2.0 %s\r\nVia: %s\r\nFrom: %s\r\nTo: %s;tag=tel2\r\nCall-ID: %s\r\nCSeq: %s\r\nContact: <sip:home@%s>\r\n%sContent-Length: %d\r\n\r\n%s",
		code, field(invite, "Via"), field(invite, "From"), field(invite, "To"), field(invite, "Call-ID"), field(invite, "CSeq"), p.sip.LocalAddr(), extra, len(body), body))
}

func TestIncomingCall(t *testing.T) {
	i := &inbox{call: &loop{pcm: make(chan engmedia.PCMFrame, 50), errs: make(chan error)}, calls: []string{"tel:+5511912345678"}}
	i.next.Store(1) // nobody has called yet
	url, token := inboxEngine(t, i)
	server := startRamal(t, url, token)
	a, b := newPhone(t, server, "G722"), newPhone(t, server, "PCMA")
	for _, p := range []*phone{a, b} {
		if m := p.register(secret); !strings.Contains(m, " 200 ") || !strings.Contains(m, "expires=300") {
			t.Fatal(m)
		}
	}
	i.next.Store(0)
	invite, other := a.next("INVITE "), b.next("INVITE ")
	if !strings.Contains(field(invite, "From"), "11912345678") || !strings.Contains(invite, "RTP/AVP 9 8 0 101") {
		t.Errorf("unexpected INVITE:\n%s", invite)
	}
	a.answer(invite, "180 Ringing", "")
	b.answer(other, "180 Ringing", "")
	time.Sleep(300 * time.Millisecond)
	a.answer(invite, "200 OK", a.sdp("sendrecv"))
	a.next("ACK ")
	cancel := b.next("CANCEL ") // the other one stops ringing
	b.answer(cancel, "200 OK", "")
	b.answer(other, "487 Request Terminated", "")
	b.next("ACK ")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	a.speak(ctx, invite, 1000)
	time.Sleep(3 * time.Second)
	if s := a.tone(1000); s < 0.7 || i.answers.Load() != 1 {
		t.Errorf("sound %.0f%%, answered %d", s*100, i.answers.Load())
	}
	close(i.call.errs) // nothing to report
	i.call.errs = nil
	from := field(invite, "From")
	a.write(fmt.Sprintf("BYE sip:home@%s SIP/2.0\r\nVia: SIP/2.0/UDP %s;branch=z9hG4bKbye1\r\nMax-Forwards: 70\r\nFrom: %s;tag=tel2\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: 7 BYE\r\nContent-Length: 0\r\n\r\n",
		server, a.sip.LocalAddr(), field(invite, "To"), from, field(invite, "Call-ID")))
	a.next(" 200 ")
	time.Sleep(700 * time.Millisecond)
	if i.call.ends.Load() != 1 {
		t.Error("the carrier call was not ended")
	}
}

func TestIncomingGivesUp(t *testing.T) {
	i := &inbox{call: &loop{pcm: make(chan engmedia.PCMFrame, 50), errs: make(chan error)}, calls: []string{"anonymous"}}
	i.next.Store(1)
	url, token := inboxEngine(t, i)
	p := newPhone(t, startRamal(t, url, token), "PCMA")
	p.register(secret)
	i.next.Store(0)
	invite := p.next("INVITE ")
	p.answer(invite, "180 Ringing", "")
	time.Sleep(300 * time.Millisecond)
	i.next.Store(1) // the caller gave up
	p.answer(p.next("CANCEL "), "200 OK", "")
	p.answer(invite, "487 Request Terminated", "")
	if i.answers.Load() != 0 {
		t.Error("answered")
	}
}

func TestBan(t *testing.T) {
	g := newGuard("home", secret)
	ip := netip.MustParseAddr("192.168.0.9")
	for range maxWrong {
		g.check(`Digest username="home", realm="mdd-sip", nonce="x", uri="u", response="0", qop=auth, nc=00000001, cnonce="a"`, "REGISTER", ip)
	}
	if !g.banned(ip) {
		t.Error("not banned")
	}
}

func TestDialed(t *testing.T) {
	for in, want := range map[string]string{
		"987654321": "+5511987654321", "33334444": "+551133334444", "21987654321": "+5521987654321", "021987654321": "+5521987654321",
		"+5521987654321": "+5521987654321", "5521987654321": "+5521987654321", "(21) 3333-4444": "+552133334444",
		"190": "", "192": "", "911": "", "0900123456": "", "08001234567": "", "03001234567": "", "0987654321": "", "033334444": "",
		"+14155550100": "", "0014155550100": "", "": "", "0": "", "sip:x": "", "*100#": "", "909021987654321": "",
	} {
		if got, _ := dialed(in, "11", false); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
	if got, _ := dialed("987654321", "", false); got != "" {
		t.Errorf("without an area code it became %q", got)
	}
}

func TestDialedInternational(t *testing.T) {
	for in, want := range map[string]string{
		"+14155550100": "+14155550100", "+1 (415) 555-0100": "+14155550100", "+351912345678": "+351912345678", "+442079460000": "+442079460000",
		// Brazilian numbers keep their own rules.
		"987654321": "+5511987654321", "+5521987654321": "+5521987654321", "+55190": "", "+5508001234567": "", "+5509001234567": "", "+551112345678": "",
		// Without + it is never a call abroad.
		"14155550100": "", "0014155550100": "", "351912345678": "", "0351912345678": "",
		"190": "", "911": "", "112": "", "+911": "", "+1911": "", "+112": "", "0900123456": "",
		"+870773123456": "", "+881612345678": "", "+882161234567": "", "+883510012345": "", "+8881234567": "", "+80012345678": "", "+80812345678": "", "+979123456789": "", "+19005550100": "",
		"+0123456789": "", "+1234567890123456": "", "+1415555;x": "", "+1415555010p": "", "++14155550100": "",
	} {
		if got, _ := dialed(in, "11", true); got != want {
			t.Errorf("%q became %q, want %q", in, got, want)
		}
	}
}

// The whole path: the phone dials abroad, and the carrier sees the number only if the option is on.
func TestInternationalCall(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprint(on), func(t *testing.T) {
			t.Parallel()
			url, token, op := simulate(t, engmedia.CodecPCMU, "answers")
			p := newPhone(t, startRamal(t, url, token, func(c *config) { c.International = on }), "PCMU")
			id, uri := p.dial("+14155550100")
			if !on {
				p.next(" 403 ")
			} else {
				ok := p.next(" 200 ")
				tag := toTag.FindStringSubmatch(field(ok, "To"))[1]
				p.write(p.request("ACK", uri, id, tag, "", ""))
				p.write(p.request("BYE", uri, id, tag, "", ""))
				p.next(" 200 ")
			}
			op.mu.Lock()
			defer op.mu.Unlock()
			if strings.Contains(op.to, "+14155550100") != on {
				t.Errorf("option=%t, but the carrier saw a call=%t", on, op.to != "")
			}
		})
	}
}

// An offer in the style of Linphone: AVPF, video and digits on two clocks.
func TestAppOffer(t *testing.T) {
	offer := "v=0\r\no=home 1 1 IN IP4 192.168.0.7\r\ns=Talk\r\nc=IN IP4 192.168.0.7\r\nt=0 0\r\na=rtcp-xr:rcvr-rtt=all:10000\r\n" +
		"m=audio 7078 RTP/AVPF 96 97 9 0 8 101 99\r\na=rtpmap:96 opus/48000/2\r\na=rtpmap:97 speex/16000\r\na=rtpmap:101 telephone-event/48000\r\na=rtpmap:99 telephone-event/8000\r\na=rtcp-fb:* trr-int 1000\r\n" +
		"m=video 9078 RTP/AVPF 96\r\na=rtpmap:96 VP8/90000\r\na=inactive\r\n"
	m, err := parseSDP([]byte(offer), "")
	if err != nil || m.codec.name != "G722" || m.codec.pt != 9 || m.event != 99 || !m.send || !m.recv || m.addr.String() != "192.168.0.7:7078" {
		t.Fatalf("%+v %v", m, err)
	}
	answer := string(buildSDP(netip.MustParseAddrPort("192.168.0.1:4000"), []codec{m.codec}, m.event, "sendrecv", 1, &m))
	audio, video := strings.Index(answer, "m=audio 4000 RTP/AVPF 9 99\r\n"), strings.Index(answer, "m=video 0 RTP/AVPF 96\r\n")
	if audio < 0 || video < audio {
		t.Error(answer)
	}
	if _, err = parseSDP([]byte(strings.ReplaceAll(offer, "RTP/AVPF", "RTP/SAVPF")), ""); err == nil {
		t.Error("accepted encrypted audio, which is not supported")
	}
}
