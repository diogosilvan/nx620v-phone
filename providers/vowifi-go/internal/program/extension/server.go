// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

const (
	maxContacts = 4
	regExpires  = 300 // short, so phones come back soon after a restart
	noAudio     = 45 * time.Second
)

type config struct {
	Listen   string `json:"listen"` // private address and port, e.g. 192.168.0.1:5062
	User     string `json:"user"`
	Password string `json:"password"`
	Engine   string `json:"engine"`
	Token    string `json:"token"`
	AreaCode string `json:"area_code,omitempty"` // completes numbers dialed without one
	Register bool   `json:"register,omitempty"`  // start the line and keep it registered
	MaxCall  int    `json:"max_call_minutes,omitempty"`

	International bool `json:"international,omitempty"` // accept numbers of other countries, dialed with +

	// Customer service numbers of carriers (103xx, 105xx and 106xx) that may be dialed, and the domain
	// that tells the carrier where such a short number is valid, e.g. ims.mnc011.mcc724.3gppnetwork.org.
	ServiceNumbers []string `json:"service_numbers,omitempty"`
	ServiceContext string   `json:"service_context,omitempty"`
}

var (
	serviceNumber  = regexp.MustCompile(`^10[356]\d{2}$`)
	serviceContext = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,120}[a-z0-9])?$`)
)

// callee turns what was dialed into what the engine calls.
func (c *config) callee(raw string) (string, error) {
	if serviceNumber.MatchString(raw) && slices.Contains(c.ServiceNumbers, raw) {
		return "tel:" + raw + ";phone-context=" + c.ServiceContext, nil
	}
	return dialed(raw, c.AreaCode, c.International)
}

func (c *config) validate() error {
	at, err := netip.ParseAddrPort(c.Listen)
	switch {
	case err != nil || !local(at.Addr()) || at.Addr().IsUnspecified():
		return errors.New("listen must be a private IPv4 address with a port")
	case !regexp.MustCompile(`^[A-Za-z0-9._-]{1,32}$`).MatchString(c.User):
		return errors.New("invalid user")
	case len(c.Password) < 12:
		return errors.New("password needs 12 characters or more")
	case c.AreaCode != "" && !regexp.MustCompile(`^[1-9][1-9]$`).MatchString(c.AreaCode):
		return errors.New("invalid area_code")
	case len(c.ServiceNumbers) > 0 && !serviceContext.MatchString(c.ServiceContext):
		return errors.New("service_numbers needs service_context")
	case slices.ContainsFunc(c.ServiceNumbers, func(n string) bool { return !serviceNumber.MatchString(n) }):
		return errors.New("service_numbers accepts only 103xx, 105xx and 106xx")
	case c.MaxCall < 0 || c.MaxCall > 600:
		return errors.New("max_call_minutes: 0 to 600")
	}
	if c.MaxCall == 0 {
		c.MaxCall = 120
	}
	return nil
}

// local accepts private networks only; the carrier-grade NAT range (100.64/10) is not one.
func local(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.Is4() && (ip.IsPrivate() || ip.IsLoopback())
}

var (
	allowed = regexp.MustCompile(`^\+55[1-9][1-9](9\d{8}|[2-5]\d{7})$`)
	foreign = regexp.MustCompile(`^\+[1-9]\d{7,14}$`)
	// Not ordinary lines of a country: satellite phones, global networks, shared cost, premium and toll-free
	// numbers, and the +1 area code of premium calls. Most of them are expensive and common in fraud.
	special = regexp.MustCompile(`^\+(55|87|88[1238]|80[08]|979|1900)`)
)

// dialed accepts ordinary Brazilian numbers: no emergency, toll-free or premium calls. With international,
// it also accepts numbers of other countries, but only when written with + so that a typo never becomes one.
func dialed(raw, areaCode string, international bool) (string, error) {
	n := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "", ".", "").Replace(raw)
	if !strings.HasPrefix(n, "+") {
		n, trunk := strings.CutPrefix(n, "0")
		switch {
		case trunk && len(n) != 10 && len(n) != 11: // 0900 and the like must not turn into a local number
			return "", errors.New("number refused")
		case (len(n) == 8 || len(n) == 9) && areaCode != "":
			raw = "+55" + areaCode + n
		case len(n) == 10 || len(n) == 11:
			raw = "+55" + n
		default:
			raw = "+" + n
		}
	} else {
		raw = n
		if international && foreign.MatchString(raw) && !special.MatchString(raw) {
			return raw, nil
		}
	}
	if !allowed.MatchString(raw) {
		return "", errors.New("number refused")
	}
	return raw, nil
}

type contact struct {
	uri     sip.Uri
	addr    string
	expires time.Time
}

// call is the only call in progress.
type call struct {
	id       string // at the provider
	sipID    string // Call-ID on the phone side
	tag      string // our tag
	voice    *voice
	codec    codec
	hangup   chan string
	acks     chan struct{}
	version  int
	remote   sip.Uri
	addr     string
	from, to string // headers of the requests we send
	cseq     uint32
}

type server struct {
	cfg    config
	ip     netip.Addr
	laddr  sip.Addr
	guard  *guard
	engine *vowifiipc.Client
	tp     *sip.TransportLayer
	tx     *sip.TransactionLayer
	ctx    context.Context
	seq    int
	prefix string
	wait   sync.WaitGroup

	mu       sync.Mutex
	contacts map[string]contact
	busy     bool
	current  *call
}

// The library would log phone numbers.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func init() { sip.SetDefaultLogger(quiet) }

func newServer(ctx context.Context, cfg config) (*server, error) {
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	engine, err := vowifiipc.NewClient(cfg.Engine, cfg.Token, nil)
	if err != nil {
		return nil, err
	}
	at := netip.MustParseAddrPort(cfg.Listen)
	conn, err := net.ListenUDP("udp4", net.UDPAddrFromAddrPort(at))
	if err != nil {
		return nil, err
	}
	at = conn.LocalAddr().(*net.UDPAddr).AddrPort()
	s := &server{cfg: cfg, ip: at.Addr().Unmap(), laddr: sip.Addr{IP: at.Addr().AsSlice(), Port: int(at.Port())}, guard: newGuard(cfg.User, cfg.Password),
		engine: engine, ctx: ctx, contacts: map[string]contact{}, prefix: "sip-" + strconv.FormatInt(time.Now().UnixMilli(), 36)}
	s.tp = sip.NewTransportLayer(net.DefaultResolver, sip.NewParser(), nil, sip.WithTransportLayerLogger(quiet))
	s.tx = sip.NewTransactionLayer(s.tp, sip.WithTransactionLayerLogger(quiet))
	s.tx.OnRequest(s.handle)
	go func() { _ = s.tp.ServeUDP(conn) }()
	return s, nil
}

func (s *server) close() {
	s.wait.Wait()
	s.tx.Close()
	_ = s.tp.Close()
}

func (s *server) op(kind string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	return fmt.Sprintf("%s-%s-%d", s.prefix, kind, s.seq)
}

func reply(tx *sip.ServerTx, req *sip.Request, code int, reason, tag string, body []byte, headers ...sip.Header) *sip.Response {
	res := sip.NewResponseFromRequest(req, code, reason, body)
	if h := res.To(); h != nil && tag != "" {
		h.Params.Add("tag", tag)
	}
	for _, h := range headers {
		res.AppendHeader(h)
	}
	if body != nil {
		res.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	}
	_ = tx.Respond(res)
	return res
}

func source(req *sip.Request) netip.Addr {
	at, err := netip.ParseAddrPort(req.Source())
	if err != nil {
		return netip.Addr{}
	}
	return at.Addr().Unmap()
}

func (s *server) handle(req *sip.Request, tx *sip.ServerTx) {
	from := source(req)
	if !local(from) || s.guard.banned(from) || req.CallID() == nil || req.From() == nil || req.To() == nil || req.CSeq() == nil {
		tx.Terminate() // no answer: do not advertise the service
		return
	}
	switch req.Method {
	case sip.REGISTER:
		s.register(req, tx, from)
	case sip.INVITE:
		s.invite(req, tx, from)
	case sip.ACK: // the ACK of a 200 is a new request, outside the INVITE transaction
		if c := s.dialog(req); c != nil {
			select {
			case c.acks <- struct{}{}:
			default:
			}
		}
		tx.Terminate()
	case sip.BYE:
		c := s.dialog(req)
		if c == nil {
			reply(tx, req, 481, "Call Does Not Exist", "", nil)
			return
		}
		reply(tx, req, 200, "OK", "", nil)
		c.end("phone")
	case sip.INFO:
		s.info(req, tx)
	case sip.OPTIONS:
		reply(tx, req, 200, "OK", "", nil, sip.NewHeader("Allow", allow), sip.NewHeader("Accept", "application/sdp"))
	case sip.CANCEL:
		reply(tx, req, 481, "Call Does Not Exist", "", nil)
	default:
		reply(tx, req, 405, "Method Not Allowed", "", nil, sip.NewHeader("Allow", allow))
	}
}

const allow = "INVITE, ACK, CANCEL, BYE, INFO, OPTIONS"

func (s *server) authorized(req *sip.Request, tx *sip.ServerTx, from netip.Addr) bool {
	header := ""
	if h := req.GetHeader("Authorization"); h != nil {
		header = h.Value()
	}
	ok, stale := s.guard.check(header, string(req.Method), from)
	if !ok {
		if header != "" && !stale {
			log.Printf("wrong password from %s", from)
		}
		reply(tx, req, 401, "Unauthorized", "", nil, sip.NewHeader("WWW-Authenticate", s.guard.challenge(stale)))
	}
	return ok
}

func (s *server) register(req *sip.Request, tx *sip.ServerTx, from netip.Addr) {
	if !s.authorized(req, tx, from) {
		return
	}
	expires := regExpires
	if h := req.GetHeader("Expires"); h != nil {
		if n, err := strconv.Atoi(strings.TrimSpace(h.Value())); err == nil && n >= 0 {
			expires = min(n, regExpires)
		}
	}
	s.mu.Lock()
	for _, raw := range req.GetHeaders("Contact") {
		if strings.TrimSpace(raw.Value()) == "*" {
			if expires == 0 {
				clear(s.contacts)
			}
			continue
		}
		var uri sip.Uri
		var params sip.HeaderParams
		if _, err := sip.ParseAddressValue(raw.Value(), &uri, &params); err != nil {
			continue
		}
		ttl := expires
		if v, ok := params.Get("expires"); ok {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 {
				ttl = min(n, regExpires)
			}
		}
		key := uri.String()
		if ttl == 0 {
			delete(s.contacts, key)
			continue
		}
		if _, known := s.contacts[key]; !known {
			// A phone that moved replaces its old contact; otherwise the oldest one leaves.
			oldest := ""
			for k, c := range s.contacts {
				if c.addr == req.Source() {
					oldest = k
					break
				}
				if len(s.contacts) >= maxContacts && (oldest == "" || c.expires.Before(s.contacts[oldest].expires)) {
					oldest = k
				}
			}
			delete(s.contacts, oldest)
			log.Printf("phone registered: %s", from)
		}
		s.contacts[key] = contact{uri: uri, addr: req.Source(), expires: time.Now().Add(time.Duration(ttl) * time.Second)}
	}
	var list []sip.Header
	for _, c := range s.liveLocked() {
		list = append(list, sip.NewHeader("Contact", fmt.Sprintf("<%s>;expires=%d", c.uri.String(), int(time.Until(c.expires).Seconds()+0.5))))
	}
	s.mu.Unlock()
	reply(tx, req, 200, "OK", "", nil, list...)
}

func (s *server) liveLocked() []contact {
	var out []contact
	for k, c := range s.contacts {
		if time.Now().After(c.expires) {
			delete(s.contacts, k)
			continue
		}
		out = append(out, c)
	}
	return out
}

func (s *server) live() []contact {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveLocked()
}

func (s *server) take() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy || s.ctx.Err() != nil {
		return false
	}
	s.busy = true
	s.wait.Add(1)
	return true
}

func (s *server) release() {
	s.mu.Lock()
	s.busy, s.current = false, nil
	s.mu.Unlock()
	s.wait.Done()
}

func (s *server) setCurrent(c *call) {
	s.mu.Lock()
	s.current = c
	s.mu.Unlock()
}

// dialog finds the call by Call-ID and by our tag, known only to its participants.
func (s *server) dialog(req *sip.Request) *call {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.current
	if c == nil || req.CallID().Value() != c.sipID {
		return nil
	}
	if tag, _ := req.To().Params.Get("tag"); tag != c.tag {
		return nil
	}
	return c
}

func (c *call) end(who string) {
	select {
	case c.hangup <- who:
	default:
	}
}

func (s *server) contactHeader() sip.Header {
	return sip.NewHeader("Contact", fmt.Sprintf("<sip:%s@%s:%d>", s.cfg.User, s.ip, s.laddr.Port))
}

// reinvite handles hold, resume and a phone that changes its address.
func (s *server) reinvite(req *sip.Request, tx *sip.ServerTx, from netip.Addr) {
	c := s.dialog(req)
	if c == nil {
		reply(tx, req, 481, "Call Does Not Exist", "", nil)
		return
	}
	event, direction, offer := eventPT, "sendrecv", []codec{c.codec}
	var asked *media
	if len(req.Body()) > 0 {
		m, err := parseSDP(req.Body(), c.codec.name)
		if err != nil {
			reply(tx, req, 488, "Not Acceptable Here", c.tag, nil)
			return
		}
		c.voice.setPeer(m, from)
		asked = &m
		event, offer = m.event, []codec{m.codec}
		switch {
		case !m.send && !m.recv:
			direction = "inactive"
		case !m.send:
			direction = "recvonly"
		case !m.recv:
			direction = "sendonly"
		}
	}
	s.mu.Lock()
	c.version++
	version := c.version
	s.mu.Unlock()
	res := reply(tx, req, 200, "OK", c.tag, buildSDP(c.voice.local(), offer, event, direction, version, asked), s.contactHeader())
	go s.waitACK(c, tx, res)
}

// waitACK repeats the 200 until the phone confirms it.
func (s *server) waitACK(c *call, tx *sip.ServerTx, res *sip.Response) bool {
	limit, gap := time.After(32*time.Second), 500*time.Millisecond
	for {
		select {
		case <-c.acks:
			return true
		case <-tx.Done():
			return false
		case <-limit:
			return false
		case <-time.After(gap):
			_ = tx.Respond(res)
			gap = min(gap*2, 4*time.Second)
		}
	}
}

func (s *server) invite(req *sip.Request, tx *sip.ServerTx, from netip.Addr) {
	if req.To().Params.Has("tag") {
		s.reinvite(req, tx, from)
		return
	}
	if !s.authorized(req, tx, from) {
		return
	}
	number, err := s.cfg.callee(req.Recipient.User)
	if err != nil {
		log.Print("call refused: number not allowed")
		reply(tx, req, 403, "Number Not Allowed", "", nil)
		return
	}
	peer, err := parseSDP(req.Body(), "")
	if err != nil {
		reply(tx, req, 488, "Not Acceptable Here", "", nil)
		return
	}
	if !s.take() {
		reply(tx, req, 486, "Busy Here", "", nil)
		return
	}
	defer s.release()
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	if !tx.OnCancel(func(*sip.Request) { cancel() }) {
		return
	}
	c := &call{id: s.op("outgoing"), sipID: req.CallID().Value(), tag: sip.GenerateTagN(16), codec: peer.codec, hangup: make(chan string, 1), acks: make(chan struct{}, 1),
		addr: req.Source(), version: 1, cseq: 1}
	if h := req.Contact(); h != nil {
		c.remote = h.Address
	} else {
		c.remote = req.From().Address
	}
	// In our own requests within the dialog the roles are swapped.
	c.to = req.From().Value()
	c.from = req.To().Value() + ";tag=" + c.tag
	reply(tx, req, 180, "Ringing", c.tag, nil, s.contactHeader())
	refuse := func(code int, reason string) {
		if ctx.Err() == nil || s.ctx.Err() != nil {
			reply(tx, req, code, reason, c.tag, nil)
		}
	}
	mediaCtx, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer stop()
	l, err := openLink(mediaCtx, s.cfg.Engine, s.cfg.Token, c.id, c.codec.rate)
	if err != nil {
		log.Printf("outgoing call: provider media unavailable: %s", cause(err))
		refuse(503, "Service Unavailable")
		return
	}
	defer l.close()
	dial, done := context.WithTimeout(ctx, 60*time.Second)
	_, err = s.engine.StartCall(dial, vowifiipc.StartCallRequest{OperationID: s.op("dial"), CallID: c.id, MediaSessionID: c.id, Callee: number, MediaBufferMS: 200})
	done()
	if err != nil {
		text := strings.ToLower(cause(err))
		log.Printf("outgoing call: not completed (%s): %.100s", code(err), digits.ReplaceAllString(cause(err), "#"))
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			refuse(480, "Temporarily Unavailable")
		case strings.Contains(text, "busy"):
			refuse(486, "Busy Here")
		case strings.Contains(text, "not_running") || strings.Contains(text, "unavailable"):
			refuse(503, "Service Unavailable")
		default:
			refuse(480, "Temporarily Unavailable")
		}
		return
	}
	defer s.hangEngine(c)
	if ctx.Err() != nil { // canceled at the very moment it was answered
		return
	}
	if err = s.openVoice(c, peer, from); err != nil {
		refuse(500, "Server Internal Error")
		return
	}
	defer c.voice.conn.Close()
	s.setCurrent(c)
	res := reply(tx, req, 200, "OK", c.tag, buildSDP(c.voice.local(), []codec{peer.codec}, peer.event, "sendrecv", 1, &peer), s.contactHeader(), sip.NewHeader("Allow", allow))
	go func() {
		if !s.waitACK(c, tx, res) {
			c.end("missing ACK")
		}
	}()
	s.talk(c, l, "outgoing")
}

func (s *server) openVoice(c *call, peer media, from netip.Addr) error {
	v, err := newVoice(s.ip, func(digit string) { go s.digit(c, digit, 160) })
	if err != nil {
		return err
	}
	c.voice = v
	v.setPeer(peer, from)
	return nil
}

// talk joins both sides until someone hangs up, then ends the phone side.
func (s *server) talk(c *call, l *link, kind string) {
	began := time.Now()
	c.voice.mu.Lock()
	c.voice.lastRTP = began
	c.voice.mu.Unlock()
	go c.voice.readPhone(l.send)
	go c.voice.writePhone(l.frames)
	limit := time.NewTimer(time.Duration(s.cfg.MaxCall) * time.Minute)
	defer limit.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	who := ""
	for who == "" {
		select {
		case who = <-c.hangup:
		case <-l.ended:
			who = "remote party"
		case <-limit.C:
			who = "duration limit"
		case <-s.ctx.Done():
			who = "shutdown"
		case <-tick.C:
			if c.voice.silentFor() > noAudio {
				who = "no audio from the phone"
			}
		}
	}
	if who != "phone" {
		s.bye(c)
	}
	c.voice.mu.Lock()
	log.Printf("call %s: codec=%s seconds=%.0f ended_by=%q rtp_received=%d rtp_sent=%d", kind, c.codec.name, time.Since(began).Seconds(), who, c.voice.received, c.voice.sent)
	c.voice.mu.Unlock()
}

func (s *server) hangEngine(c *call) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 10*time.Second)
	defer cancel()
	// If the remote party hung up first, the call is gone and an error is expected.
	_, _ = s.engine.EndCall(ctx, vowifiipc.EndCallRequest{OperationID: s.op("end"), CallID: c.id, ReasonCode: "user_hangup"})
}

func (s *server) request(method sip.RequestMethod, uri sip.Uri, addr, from, to, callID string, cseq uint32) *sip.Request {
	req := sip.NewRequest(method, uri)
	via := &sip.ViaHeader{ProtocolName: "SIP", ProtocolVersion: "2.0", Transport: "UDP", Host: s.ip.String(), Port: s.laddr.Port, Params: sip.NewParams()}
	via.Params.Add("branch", sip.GenerateBranchN(16))
	via.Params.Add("rport", "")
	req.AppendHeader(via)
	for _, h := range [][2]string{{"From", from}, {"To", to}} {
		var u sip.Uri
		params := sip.NewParams()
		name, err := sip.ParseAddressValue(h[1], &u, &params)
		if err != nil {
			continue
		}
		if h[0] == "From" {
			req.AppendHeader(&sip.FromHeader{DisplayName: name, Address: u, Params: params})
		} else {
			req.AppendHeader(&sip.ToHeader{DisplayName: name, Address: u, Params: params})
		}
	}
	id, hops := sip.CallIDHeader(callID), sip.MaxForwardsHeader(70)
	req.AppendHeader(&id)
	req.AppendHeader(&sip.CSeqHeader{SeqNo: cseq, MethodName: method})
	req.AppendHeader(&hops)
	req.AppendHeader(s.contactHeader())
	req.SetTransport("UDP")
	req.SetDestination(addr)
	req.Laddr = s.laddr
	return req
}

func (s *server) bye(c *call) {
	s.mu.Lock()
	c.cseq++
	req := s.request(sip.BYE, c.remote, c.addr, c.from, c.to, c.sipID, c.cseq)
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 4*time.Second)
	defer cancel()
	tx, err := s.tx.Request(ctx, req)
	if err != nil {
		return
	}
	defer tx.Terminate()
	select {
	case <-tx.Responses():
	case <-tx.Done():
	case <-ctx.Done():
	}
}

var infoDigit = regexp.MustCompile(`(?im)^\s*(?:Signal\s*=\s*)?([0-9A-D*#])\s*$`)

func (s *server) info(req *sip.Request, tx *sip.ServerTx) {
	c := s.dialog(req)
	if c == nil {
		reply(tx, req, 481, "Call Does Not Exist", "", nil)
		return
	}
	if m := infoDigit.FindSubmatch(req.Body()); m != nil {
		go s.digit(c, strings.ToUpper(string(m[1])), 160)
	}
	reply(tx, req, 200, "OK", "", nil)
}

func (s *server) digit(c *call, digit string, ms int) {
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	if _, err := s.engine.SendDTMF(ctx, vowifiipc.SendDTMFRequest{OperationID: s.op("digit"), CallID: c.id, Signal: digit, DurationMS: ms}); err != nil {
		log.Printf("digit not sent (%s)", code(err))
	}
}

func cause(err error) string {
	var response *vowifiipc.ResponseError
	if errors.As(err, &response) {
		return response.Failure.Code + " " + response.Failure.Detail
	}
	return err.Error()
}

// digits finds anything long enough to be a phone number. A SIP status has three digits.
var digits = regexp.MustCompile(`\d{4,}`)

// code keeps phone numbers out of the log.
func code(err error) string {
	var response *vowifiipc.ResponseError
	if errors.As(err, &response) {
		return response.Failure.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "no_answer"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return "internal_error"
}
