// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"log"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

const poll = 300 * time.Millisecond

var callerNumber = regexp.MustCompile(`^(?:sips?:|tel:)?(\+?\d{3,15})(?:[;@].*)?$`)

func callerID(raw string) string {
	if m := callerNumber.FindStringSubmatch(strings.Trim(strings.TrimSpace(raw), "<>")); m != nil {
		if n, ok := strings.CutPrefix(m[1], "+55"); ok && len(n) >= 10 { // as it is dialed locally
			return n
		}
		return m[1]
	}
	return "anonymous"
}

// watch waits for carrier calls and, if asked to, keeps the line registered.
func (s *server) watch() {
	seen, state := "", ""
	var retry time.Time
	backoff := time.Minute
	var broken time.Time
	for s.ctx.Err() == nil {
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(poll):
		}
		ctx, cancel := context.WithTimeout(s.ctx, 3*time.Second)
		status, err := s.engine.Status(ctx)
		cancel()
		if err != nil {
			continue
		}
		now := string(status.Runtime.Condition)
		if now != state {
			log.Printf("line: %s", now)
			state = now
		}
		if status.Runtime.Condition != vowifiipc.RuntimeRunning {
			if s.cfg.Register && time.Now().After(retry) &&
				(status.Runtime.Condition == vowifiipc.RuntimeStopped || status.Runtime.Condition == vowifiipc.RuntimeFailed) {
				start, cancel := context.WithTimeout(s.ctx, 65*time.Second)
				_, err := s.engine.Start(start, vowifiipc.LifecycleRequest{OperationID: s.op("start")})
				cancel()
				if code(err) == "runtime_busy" {
					// A stop that ran out of time left the old line behind. Until it is closed
					// again, every start is refused before it reaches the carrier.
					stop, cancel := context.WithTimeout(s.ctx, 30*time.Second)
					_, err := s.engine.Stop(stop, vowifiipc.LifecycleRequest{OperationID: s.op("stop")})
					cancel()
					log.Printf("line: closing the previous one (%s)", outcome(err))
					retry = time.Now().Add(5 * time.Second)
				} else if err != nil {
					// Every attempt authenticates with the carrier: wait longer each time.
					log.Printf("line: registration failed (%s); next attempt in %s", code(err), backoff)
					retry, backoff = time.Now().Add(backoff), min(backoff*3, 30*time.Minute)
				} else {
					retry, backoff = time.Now().Add(time.Minute), time.Minute
				}
			}
			continue
		}
		// The engine leaves a dead line "running". Its own registration retries come first;
		// a closed tunnel never comes back by itself.
		if !s.cfg.Register || !status.RequiresIdleRecovery() || status.ActiveCall != nil {
			broken = time.Time{}
		} else if broken.IsZero() {
			broken = time.Now()
		} else if wait := repair(status); time.Since(broken) > wait && time.Now().After(retry) {
			broken = time.Time{}
			log.Print("line: lost; restarting it")
			stop, cancel := context.WithTimeout(s.ctx, 30*time.Second)
			_, err := s.engine.Stop(stop, vowifiipc.LifecycleRequest{OperationID: s.op("stop"), RequireIdle: true})
			cancel()
			if err != nil {
				log.Printf("line: stop failed (%s)", code(err))
			}
			continue
		}
		p := status.PendingIncomingCall
		if p == nil {
			seen = ""
			continue
		}
		if p.CallID == seen || status.ActiveCall != nil || len(s.live()) == 0 || !s.take() {
			continue // no phone: let it ring, the carrier decides (voicemail)
		}
		seen = p.CallID
		go func(p vowifiipc.PendingIncomingCall) {
			defer s.release()
			s.incoming(p)
		}(*p)
	}
}

func outcome(err error) string {
	if err == nil {
		return "ok"
	}
	return code(err)
}

func repair(status vowifiipc.Snapshot) time.Duration {
	if status.Tunnel.Condition == vowifiipc.LayerDegraded {
		return 2 * time.Second
	}
	return 3 * time.Minute
}

type answer struct {
	c    *call
	peer media
}

func (s *server) incoming(p vowifiipc.PendingIncomingCall) {
	targets := s.live()
	log.Printf("incoming call: ringing %d phone(s)", len(targets))
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	caller, id := callerID(p.Caller), s.op("incoming")
	v, err := newVoice(s.ip, nil)
	if err != nil {
		return
	}
	defer v.conn.Close()
	answers, over := make(chan answer), make(chan int, len(targets))
	for _, t := range targets {
		go func() { over <- s.ring(ctx, t, caller, v, answers) }()
	}
	tick := time.NewTicker(poll)
	defer tick.Stop()
	var a answer
	declined := false
	for left := len(targets); a.c == nil; {
		select {
		case a = <-answers:
			cancel() // stop ringing the others
		case code := <-over:
			left--
			declined = declined || code == 603 || code == 486
			if left > 0 {
				continue
			}
			if declined {
				_, _ = s.engine.RejectIncomingCall(s.ctx, vowifiipc.RejectIncomingCallRequest{OperationID: s.op("reject"), CallID: p.CallID, ReasonCode: "declined"})
			}
			log.Printf("incoming call: not answered (declined=%t)", declined)
			return
		case <-s.ctx.Done():
			return
		case <-tick.C:
			query, done := context.WithTimeout(s.ctx, 3*time.Second)
			status, err := s.engine.Status(query)
			done()
			if err == nil && (status.PendingIncomingCall == nil || status.PendingIncomingCall.CallID != p.CallID) {
				log.Print("incoming call: the caller gave up")
				return
			}
		}
	}
	c := a.c
	c.id = p.CallID
	v.dtmf = func(digit string) { go s.digit(c, digit, 160) }
	at, _ := netip.ParseAddrPort(c.addr)
	v.setPeer(a.peer, at.Addr().Unmap())
	s.setCurrent(c)
	mediaCtx, stop := context.WithCancel(context.WithoutCancel(s.ctx))
	defer stop()
	l, err := openLink(mediaCtx, s.cfg.Engine, s.cfg.Token, id, c.codec.rate)
	if err != nil {
		log.Printf("incoming call: provider media unavailable: %s", code(err))
		s.bye(c)
		return
	}
	defer l.close()
	accept, done := context.WithTimeout(s.ctx, 15*time.Second)
	_, err = s.engine.AnswerIncomingCall(accept, vowifiipc.AnswerIncomingCallRequest{OperationID: s.op("answer"), CallID: p.CallID, MediaSessionID: id, MediaBufferMS: 200})
	done()
	if err != nil {
		log.Printf("incoming call: not answered (%s)", code(err))
		s.bye(c)
		return
	}
	defer s.hangEngine(c)
	s.talk(c, l, "incoming")
}

// ring rings one phone and returns the final status code, or 0 if it was canceled.
func (s *server) ring(ctx context.Context, t contact, caller string, v *voice, answers chan<- answer) int {
	tag, callID := sip.GenerateTagN(16), sip.GenerateTagN(24)+"@"+s.ip.String()
	from := `"` + caller + `" <sip:` + caller + "@" + s.ip.String() + ">;tag=" + tag
	to := "<" + t.uri.String() + ">"
	req := s.request(sip.INVITE, t.uri, t.addr, from, to, callID, 1)
	req.AppendHeader(sip.NewHeader("Allow", allow))
	req.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	req.SetBody(buildSDP(v.local(), codecs, eventPT, "sendrecv", 1, nil))
	tx, err := s.tx.Request(context.WithoutCancel(ctx), req)
	if err != nil {
		return 503
	}
	cancelled, stop := false, ctx.Done()
	var limit <-chan time.Time
	provisional, hangup := false, func() {
		out := sip.NewRequest(sip.CANCEL, req.Recipient)
		out.AppendHeader(sip.HeaderClone(req.Via()))
		out.AppendHeader(sip.HeaderClone(req.From()))
		out.AppendHeader(sip.HeaderClone(req.To()))
		out.AppendHeader(sip.HeaderClone(req.CallID()))
		out.AppendHeader(&sip.CSeqHeader{SeqNo: 1, MethodName: sip.CANCEL})
		hops := sip.MaxForwardsHeader(70)
		out.AppendHeader(&hops)
		out.SetTransport("UDP")
		out.SetDestination(t.addr)
		out.Laddr = s.laddr
		go func() {
			if ctx, err := s.tx.Request(context.WithoutCancel(ctx), out); err == nil {
				select {
				case <-ctx.Responses():
				case <-time.After(4 * time.Second):
				}
				ctx.Terminate()
			}
		}()
	}
	for {
		select {
		case <-stop:
			stop, cancelled, limit = nil, true, time.After(5*time.Second)
			if provisional { // no CANCEL before the first 1xx (RFC 3261, 9.1)
				hangup()
			}
		case <-limit:
			tx.Terminate()
			return 0
		case <-tx.Done():
			if cancelled {
				return 0
			}
			return 408
		case res := <-tx.Responses():
			if res == nil {
				continue
			}
			if res.IsProvisional() {
				if !provisional && cancelled {
					hangup()
				}
				provisional = true
				continue
			}
			if !res.IsSuccess() {
				return res.StatusCode
			}
			c := &call{sipID: callID, tag: tag, voice: v, hangup: make(chan string, 1), acks: make(chan struct{}, 1), version: 1, remote: t.uri, addr: t.addr, from: from, to: res.To().Value(), cseq: 1}
			if h := res.Contact(); h != nil {
				c.remote = h.Address
			}
			ack := func() {
				a := s.request(sip.ACK, c.remote, c.addr, c.from, c.to, callID, 1)
				_ = s.tp.WriteMsg(a)
			}
			ack()
			tx.OnRetransmission(func(*sip.Response) { ack() })
			peer, err := parseSDP(res.Body(), "")
			c.codec = peer.codec
			if err == nil && !cancelled {
				select {
				case answers <- answer{c, peer}:
					return 200
				case <-ctx.Done():
				}
			}
			s.bye(c) // answered too late, or no codec in common
			return 488
		}
	}
}
