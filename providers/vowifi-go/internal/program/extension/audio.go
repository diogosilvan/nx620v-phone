// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/rtp"
	"github.com/zaf/g711"
)

// codec on the phone side. G.722 carries 16 kHz audio, but its RTP clock is 8000 by definition (RFC 3551).
type codec struct {
	name string
	pt   uint8
	rate int
}

var codecs = []codec{{"G722", 9, 16000}, {"PCMA", 8, 8000}, {"PCMU", 0, 8000}}

const eventPT = 101

type media struct {
	addr  netip.AddrPort
	codec codec
	event int      // telephone-event payload type, or -1
	send  bool     // the peer wants to receive
	recv  bool     // the peer will send
	lines []string // m= lines of the offer, in order; the answer must mirror all of them
	audio int      // which of them is the accepted audio
}

// parseSDP picks the first codec of the peer that we also support.
func parseSDP(body []byte, only string) (media, error) {
	m := media{event: -1, send: true, recv: true}
	var host string
	var order []string
	names := map[string]string{"0": "PCMU", "8": "PCMA", "9": "G722"}
	port, audio, first := 0, false, true
	for _, line := range strings.Split(strings.ReplaceAll(string(body), "\r", ""), "\n") {
		if len(line) < 2 || line[1] != '=' {
			continue
		}
		value := line[2:]
		switch line[0] {
		case 'm':
			f := strings.Fields(value)
			m.lines = append(m.lines, value)
			audio = first && len(f) > 3 && f[0] == "audio" && (f[2] == "RTP/AVP" || f[2] == "RTP/AVPF")
			if audio {
				m.audio = len(m.lines) - 1
				first = false
				port, _ = strconv.Atoi(strings.Split(f[1], "/")[0])
				order = f[3:]
			}
		case 'c':
			if f := strings.Fields(value); len(f) == 3 && f[1] == "IP4" && (host == "" || audio) {
				host = f[2]
			}
		case 'a':
			if !audio && !first {
				continue
			}
			if rest, ok := strings.CutPrefix(value, "rtpmap:"); ok {
				if pt, name, ok := strings.Cut(rest, " "); ok {
					name = strings.ToUpper(name)
					names[pt] = strings.Split(name, "/")[0]
					if names[pt] == "TELEPHONE-EVENT" && !strings.HasPrefix(name, "TELEPHONE-EVENT/8000") {
						names[pt] = "" // digits on another codec's clock
					}
				}
			}
			switch value {
			case "sendonly":
				m.send = false
			case "recvonly":
				m.recv = false
			case "inactive":
				m.send, m.recv = false, false
			}
		}
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || port < 1 || port > 65535 {
		return m, errors.New("SDP without RTP/AVP audio over IPv4")
	}
	if ip.IsUnspecified() { // old way to put a call on hold
		m.send = false
	}
	m.addr = netip.AddrPortFrom(ip, uint16(port))
	for _, pt := range order {
		n, err := strconv.Atoi(pt)
		if err != nil || n < 0 || n > 127 {
			continue
		}
		if names[pt] == "TELEPHONE-EVENT" && m.event < 0 {
			m.event = n
		}
		for _, c := range codecs {
			if m.codec.name == "" && names[pt] == c.name && (only == "" || only == c.name) {
				m.codec = c
				m.codec.pt = uint8(n)
			}
		}
	}
	if m.codec.name == "" {
		return m, errors.New("no codec in common (G.722, PCMA or PCMU)")
	}
	return m, nil
}

// buildSDP writes an offer, or the answer to offer: extra media (video) is refused with port 0.
func buildSDP(local netip.AddrPort, offered []codec, event int, direction string, version int, offer *media) []byte {
	pts, maps := "", ""
	for _, c := range offered {
		pts += fmt.Sprintf(" %d", c.pt)
		maps += fmt.Sprintf("a=rtpmap:%d %s/8000\r\n", c.pt, c.name)
	}
	if event >= 0 {
		pts += fmt.Sprintf(" %d", event)
		maps += fmt.Sprintf("a=rtpmap:%d telephone-event/8000\r\na=fmtp:%d 0-15\r\n", event, event)
	}
	profile, before, after := "RTP/AVP", "", ""
	if offer != nil {
		for i, line := range offer.lines {
			f := strings.Fields(line)
			switch {
			case i == offer.audio:
				profile = f[2]
			case len(f) < 4:
			case i < offer.audio:
				before += fmt.Sprintf("m=%s 0 %s %s\r\n", f[0], f[2], f[3])
			default:
				after += fmt.Sprintf("m=%s 0 %s %s\r\n", f[0], f[2], f[3])
			}
		}
	}
	return []byte(fmt.Sprintf("v=0\r\no=mdd 1 %d IN IP4 %s\r\ns=-\r\nc=IN IP4 %s\r\nt=0 0\r\n%sm=audio %d %s%s\r\n%sa=ptime:20\r\na=%s\r\n%s",
		version, local.Addr(), local.Addr(), before, local.Port(), profile, pts, maps, direction, after))
}

// voice connects the phone's RTP to the provider's media channel.
type voice struct {
	conn  *net.UDPConn
	dtmf  func(string)
	since time.Time

	mu        sync.Mutex
	peer      media
	signaling netip.Addr
	learned   netip.AddrPort
	lastRTP   time.Time
	received  int
	sent      int

	enc     *g722Encoder
	dec     *g722Decoder
	pending []byte // PCM short of a full frame
}

func newVoice(ip netip.Addr, dtmf func(string)) (*voice, error) {
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 0)))
	if err != nil {
		return nil, err
	}
	return &voice{conn: conn, dtmf: dtmf, enc: newG722Encoder(), dec: newG722Decoder(), since: time.Now()}, nil
}

func (v *voice) local() netip.AddrPort { return v.conn.LocalAddr().(*net.UDPAddr).AddrPort() }

func (v *voice) setPeer(m media, signaling netip.Addr) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if m.addr != v.peer.addr {
		v.learned = netip.AddrPort{}
	}
	v.peer, v.signaling, v.lastRTP = m, signaling, time.Now()
}

// silentFor tells how long the phone has sent no audio; time on hold does not count.
func (v *voice) silentFor() time.Duration {
	v.mu.Lock()
	defer v.mu.Unlock()
	if !v.peer.recv {
		return 0
	}
	return time.Since(v.lastRTP)
}

func (v *voice) decode(payload []byte, name string) []byte {
	switch name {
	case "PCMA":
		return g711.DecodeAlaw(payload)
	case "PCMU":
		return g711.DecodeUlaw(payload)
	}
	samples := v.dec.Decode(payload)
	pcm := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(pcm[i*2:], uint16(s))
	}
	return pcm
}

func (v *voice) encode(pcm []byte, name string) []byte {
	switch name {
	case "PCMA":
		return g711.EncodeAlaw(pcm)
	case "PCMU":
		return g711.EncodeUlaw(pcm)
	}
	samples := make([]int16, len(pcm)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(pcm[i*2:]))
	}
	return v.enc.Encode(samples)
}

// readPhone delivers 20 ms frames to the provider.
func (v *voice) readPhone(send func([]byte)) {
	buffer := make([]byte, 2048)
	lastEvent := uint32(0)
	haveEvent := false
	for {
		n, from, err := v.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue // ICMP port unreachable, for example
		}
		from = netip.AddrPortFrom(from.Addr().Unmap(), from.Port())
		var p rtp.Packet
		if p.Unmarshal(buffer[:n]) != nil || p.Version != 2 {
			continue
		}
		v.mu.Lock()
		peer := v.peer
		known := from.Addr() == peer.addr.Addr() || from.Addr() == v.signaling
		if known && (p.PayloadType == peer.codec.pt || int(p.PayloadType) == peer.event) {
			v.learned, v.lastRTP = from, time.Now()
			v.received++
		} else {
			known = false
		}
		v.mu.Unlock()
		if !known {
			continue
		}
		if int(p.PayloadType) == peer.event {
			// One key press repeats its timestamp over several packets.
			if len(p.Payload) >= 4 && p.Payload[0] < 16 && (!haveEvent || p.Timestamp != lastEvent) {
				haveEvent, lastEvent = true, p.Timestamp
				v.dtmf(string("0123456789*#ABCD"[p.Payload[0]]))
			}
			continue
		}
		if !peer.recv {
			continue
		}
		v.pending = append(v.pending, v.decode(p.Payload, peer.codec.name)...)
		size := peer.codec.rate / 50 * 2
		for len(v.pending) >= size {
			send(append([]byte(nil), v.pending[:size]...))
			v.pending = v.pending[size:]
		}
	}
}

// writePhone sends every provider frame to the phone.
func (v *voice) writePhone(frames <-chan []byte) {
	var seed [10]byte
	_, _ = rand.Read(seed[:])
	seq, ssrc := binary.BigEndian.Uint16(seed[:]), binary.BigEndian.Uint32(seed[2:])
	base, began := binary.BigEndian.Uint32(seed[6:]), time.Now()
	next := base
	first := true
	for pcm := range frames {
		v.mu.Lock()
		peer, to := v.peer, v.learned
		v.mu.Unlock()
		if !to.IsValid() {
			to = peer.addr
		}
		// After a pause the RTP clock catches up with real time.
		now := base + uint32(time.Since(began)/(20*time.Millisecond))*160
		mark := first
		if int32(now-next) > 5*160 {
			next, mark = now, true
		}
		if !peer.send {
			continue
		}
		packet := rtp.Packet{Header: rtp.Header{Version: 2, Marker: mark, PayloadType: peer.codec.pt, SequenceNumber: seq, Timestamp: next, SSRC: ssrc},
			Payload: v.encode(pcm, peer.codec.name)}
		if wire, err := packet.Marshal(); err == nil {
			if _, err = v.conn.WriteToUDPAddrPort(wire, to); err == nil {
				v.mu.Lock()
				v.sent++
				v.mu.Unlock()
			}
		}
		seq++
		next += 160
		first = false
	}
}

// link is the provider's media channel.
type link struct {
	socket *websocket.Conn
	ctx    context.Context
	frames chan []byte
	ended  chan struct{}
	size   int
	mu     sync.Mutex
	live   bool
}

// openLink opens the channel and passes the media self-test the provider requires before a call.
func openLink(ctx context.Context, base, token, id string, rate int) (*link, error) {
	socket, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(base, "http")+"/v1/media/"+id,
		&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}})
	if err != nil {
		return nil, err
	}
	l := &link{socket: socket, ctx: ctx, frames: make(chan []byte, 10), ended: make(chan struct{}), size: rate / 50 * 2}
	send := func(v any) error {
		b, _ := json.Marshal(v)
		return socket.Write(ctx, websocket.MessageText, b)
	}
	fail := func(err error) (*link, error) {
		socket.CloseNow()
		return nil, err
	}
	hello := map[string]any{"type": "browser.media.hello", "version": 1, "session_id": id, "ticket": "sip"}
	if rate != 8000 {
		hello["sample_rate"] = rate
	}
	if err = send(hello); err != nil {
		return fail(err)
	}
	var claimed struct{ Type, Challenge string }
	_, payload, err := socket.Read(ctx)
	if err == nil {
		err = json.Unmarshal(payload, &claimed)
	}
	if err != nil || claimed.Type != "browser.media.claimed" {
		return fail(fmt.Errorf("the provider refused the media session: %v", err))
	}
	ready := make(chan struct{})
	go l.read(ready)
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	limit := time.NewTimer(5 * time.Second)
	defer limit.Stop()
	for n := 1; ; n++ {
		select {
		case <-ready:
			l.mu.Lock()
			l.live = true
			l.mu.Unlock()
			return l, nil
		case <-l.ended:
			return fail(errors.New("the media channel was closed"))
		case <-limit.C:
			return fail(errors.New("the media channel did not become ready"))
		case <-tick.C:
		}
		frame := make([]byte, l.size)
		for i := 0; i < l.size; i += 2 {
			binary.LittleEndian.PutUint16(frame[i:], uint16(int16(4000*math.Sin(2*math.Pi*440*float64(i/2)/float64(rate)))))
		}
		if err = socket.Write(ctx, websocket.MessageBinary, frame); err == nil && n == 5 {
			err = send(map[string]any{"type": "browser.media.evidence", "version": 1, "challenge": claimed.Challenge,
				"capture_callbacks": n, "playback_callbacks": n, "played_frames": n})
		}
		if err != nil {
			return fail(err)
		}
	}
}

func (l *link) read(ready chan struct{}) {
	defer close(l.frames)
	defer close(l.ended)
	open := false
	for {
		kind, payload, err := l.socket.Read(l.ctx)
		if err != nil {
			return
		}
		if kind == websocket.MessageText {
			if !open && strings.Contains(string(payload), `"browser.media.ready"`) {
				open = true
				close(ready)
			}
			continue
		}
		l.mu.Lock()
		live := l.live
		l.mu.Unlock()
		if !live || len(payload) != l.size {
			continue
		}
		select {
		case l.frames <- payload:
		default: // the phone is late: drop the oldest frame
			select {
			case <-l.frames:
			default:
			}
			select {
			case l.frames <- payload:
			default:
			}
		}
	}
}

func (l *link) send(pcm []byte) {
	if len(pcm) == l.size {
		_ = l.socket.Write(l.ctx, websocket.MessageBinary, pcm)
	}
}

func (l *link) close() { l.socket.CloseNow() }
