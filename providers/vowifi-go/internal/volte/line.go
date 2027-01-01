// SPDX-License-Identifier: AGPL-3.0-only

// Package volte offers the modem's own VoLTE calls through the provider contract, so that
// mdd-sip can use them exactly like the calls of the VoWiFi provider.
package volte

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost/voicehost"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
)

// Modem is the router's control interface. Replies are the raw text of the command.
type Modem interface {
	AT(ctx context.Context, command string) string
	IMS(ctx context.Context) (bool, error)
	SetIMS(ctx context.Context, on bool) error
	// Answer and Hangup are the firmware's alternatives to ATA and AT+CHUP.
	Answer(ctx context.Context) string
	Hangup(ctx context.Context) string
	// Voice connects the modem's voice path to the sound card, and tells whether it was already connected.
	Voice(ctx context.Context, on bool) (was bool, err error)
}

// Factory starts the line: it registers the modem for VoLTE and opens its voice path.
type Factory struct {
	Modem Modem
	Card  Card
	// Poll is the interval between call checks; RegisterTimeout limits the registration.
	Poll, RegisterTimeout time.Duration
	// Prefix makes call identities unique across processes.
	Prefix string

	sim simMemory // only Start uses it, and the provider never runs two at once
}

const (
	active   = 0
	incoming = 4
)

type modemCall struct {
	mobileTerminated bool
	state            int
	number           string
}

var (
	callLine     = regexp.MustCompile(`\+CLCC:\s*\d+\s*,\s*(\d+)\s*,\s*(\d+)\s*,\s*\d+\s*,\s*\d+(?:\s*,\s*"([^"]*)")?`)
	registration = regexp.MustCompile(`\+CIREG:\s*\d+\s*,\s*(\d+)`)
	final        = regexp.MustCompile(`(?m)^\s*OK\s*$`)
	switchReply  = regexp.MustCompile(`(?i)set ims switch to ([01]), result is (-?\d+)`)
	dialable     = regexp.MustCompile(`^\+?\d{8,15}$`)
)

// calls lists the modem's calls; ok is false when the modem gave no usable reply.
func calls(reply string) (list []modemCall, ok bool) {
	for _, m := range callLine.FindAllStringSubmatch(reply, -1) {
		state, _ := strconv.Atoi(m[2])
		list = append(list, modemCall{m[1] == "1", state, m[3]})
	}
	return list, len(list) > 0 || final.MatchString(reply)
}

func registered(reply string) (yes, ok bool) {
	m := registration.FindStringSubmatch(reply)
	return m != nil && m[1] == "1", m != nil
}

// SwitchAccepted reads the firmware's reply to the request that turns VoLTE on or off.
func SwitchAccepted(reply string, on bool) bool {
	m := switchReply.FindStringSubmatch(reply)
	return m != nil && (m[1] == "1") == on && m[2] == "0"
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (f *Factory) Start(ctx context.Context) (service.Runtime, error) {
	was, err := f.Modem.IMS(ctx)
	if err != nil {
		return nil, &service.StageError{Layer: "ims", Code: "volte_switch_unavailable", Err: err}
	}
	alreadyReg, _ := registered(f.Modem.AT(ctx, "AT+CIREG?"))
	if !was && alreadyReg { // the switch may be read late, but a registered modem had it on
		was = true
	}
	life, cancel := context.WithCancel(context.Background())
	l := &line{f: f, ctx: life, cancel: cancel, restoreIMS: !was, done: make(chan struct{})}
	fail := func(code string, err error) (service.Runtime, error) {
		cancel()
		f.undoIPsec(ctx)
		undo, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer stop()
		err = errors.Join(err, l.restore(undo))
		log.Printf("volte: not started, %s: %s", code, strings.ReplaceAll(err.Error(), "\n", "; "))
		return nil, &service.StageError{Layer: "ims", Code: code, Err: err}
	}
	changed := false
	f.rememberSIM(ctx)
	if !alreadyReg {
		changed = f.provision(ctx)
		if ctx.Err() != nil {
			return fail("volte_not_registered", ctx.Err())
		}
	}
	if err = f.Modem.SetIMS(ctx, true); err != nil {
		return fail("volte_switch_failed", err)
	}
	if changed {
		f.Modem.AT(ctx, imsOn)
	}
	limit, stop := context.WithTimeout(ctx, f.RegisterTimeout)
	defer stop()
	fallbackAt := time.Now().Add(f.RegisterTimeout / 2)
	for {
		if yes, _ := registered(f.Modem.AT(limit, "AT+CIREG?")); yes {
			f.sim.settled, f.sim.flippedFrom = true, ""
			break
		}
		if time.Now().After(fallbackAt) && f.mayFlipIPsec(limit) {
			f.sim.settled = true
			if next, ok := f.flipIPsec(limit); ok {
				log.Printf("volte: registration pending, retrying with UA_net_ipsec=%s", next)
				if err = f.Modem.SetIMS(limit, true); err != nil {
					return fail("volte_switch_failed", err)
				}
				f.Modem.AT(limit, imsOn)
				continue
			}
		}
		if wait(limit, f.Poll) != nil {
			return fail("volte_not_registered", errors.New("the modem did not register for VoLTE"))
		}
	}
	// The firmware delivers the call's audio to the sound card only after this request.
	on, err := f.Modem.Voice(ctx, true)
	if err != nil {
		return fail("voice_path_unavailable", err)
	}
	l.restoreVoice, l.registered = !on, true
	go l.watch()
	log.Print("volte: registered")
	return l, nil
}

type line struct {
	f                        *Factory
	ctx                      context.Context
	cancel                   context.CancelFunc
	done                     chan struct{}
	restoreIMS, restoreVoice bool

	mu         sync.Mutex
	registered bool
	seq        int
	pending    *vowifiipc.PendingIncomingCall
	starting   bool // a call is being dialed or answered
	call       *call
	missing    int
	last       *call // its card may still be closing
}

func (l *line) Layers() service.Layers {
	l.mu.Lock()
	defer l.mu.Unlock()
	ready := vowifiipc.LayerStatus{Condition: vowifiipc.LayerReady, Available: true, Code: "ready"}
	ims := ready
	if !l.registered {
		ims = vowifiipc.LayerStatus{Condition: vowifiipc.LayerBlocked, Code: "ims_expired"} // the extension restarts a line that stays like this
	}
	return service.Layers{Tunnel: ready, IMS: ims, Voice: ims,
		Messaging: vowifiipc.LayerStatus{Condition: vowifiipc.LayerStopped, Code: "messages_stay_in_the_modem"}}
}

// watch follows the modem's calls and its registration.
func (l *line) watch() {
	defer close(l.done)
	checked := time.Now()
	for wait(l.ctx, l.f.Poll) == nil {
		list, ok := calls(l.f.Modem.AT(l.ctx, "AT+CLCC"))
		if ok && l.ctx.Err() == nil {
			l.observe(list)
		}
		if time.Since(checked) > 15*l.f.Poll {
			checked = time.Now()
			if yes, ok := registered(l.f.Modem.AT(l.ctx, "AT+CIREG?")); ok {
				l.mu.Lock()
				if l.registered != yes {
					log.Printf("volte: registered=%t", yes)
				}
				l.registered = yes
				l.mu.Unlock()
			}
		}
	}
}

func (l *line) observe(list []modemCall) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var ringing *modemCall
	for i := range list {
		if list[i].mobileTerminated && list[i].state == incoming {
			ringing = &list[i]
		}
	}
	switch {
	case ringing == nil:
		l.pending = nil
	case l.pending == nil && !l.starting && l.call == nil:
		l.seq++
		caller := ringing.number
		if caller == "" {
			caller = "anonymous"
		}
		l.pending = &vowifiipc.PendingIncomingCall{CallID: fmt.Sprintf("volte-%s-%d", l.f.Prefix, l.seq), Caller: caller, Callee: "line", ReceivedAt: time.Now().UTC()}
	}
	if l.call == nil {
		return
	}
	// One empty list may be a glitch; two in a row are the end of the call.
	if len(list) > 0 {
		l.missing = 0
	} else if l.missing++; l.missing >= 2 {
		l.call.over()
		l.call = nil
	}
}

func (l *line) PendingIncomingCall() (vowifiipc.PendingIncomingCall, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending == nil {
		return vowifiipc.PendingIncomingCall{}, false
	}
	return *l.pending, true
}

func (l *line) begin(id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.starting || l.call != nil {
		return errors.New("another call is in progress")
	}
	if id != "" && (l.pending == nil || l.pending.CallID != id) {
		return errors.New("the caller gave up")
	}
	if id == "" && l.pending != nil {
		return errors.New("a call is coming in")
	}
	l.starting = true
	return nil
}

func (l *line) abort() { l.mu.Lock(); l.starting = false; l.mu.Unlock() }

func (l *line) connect() (service.VoiceCall, error) {
	c, err := newCall(l)
	l.mu.Lock()
	l.starting, l.pending = false, nil // answered: it no longer rings
	if err == nil {
		l.call, l.missing = c, 0
	}
	l.mu.Unlock()
	if err != nil {
		end, cancel := context.WithTimeout(context.WithoutCancel(l.ctx), 8*time.Second)
		defer cancel()
		return nil, errors.Join(err, l.hangup(end))
	}
	return c, nil
}

func (l *line) AnswerIncomingCall(ctx context.Context, id string, _ int) (service.VoiceCall, error) {
	if err := l.begin(id); err != nil {
		return nil, err
	}
	limit, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	l.f.Modem.Answer(limit)
	began, again := time.Now(), false
	for {
		if list, ok := calls(l.f.Modem.AT(limit, "AT+CLCC")); ok {
			ringing := false
			for _, c := range list {
				if c.state == active {
					return l.connect()
				}
				ringing = ringing || c.state == incoming
			}
			if !ringing && len(list) == 0 {
				l.abort()
				return nil, errors.New("the caller gave up")
			}
		}
		if !again && time.Since(began) > 3*l.f.Poll {
			again = true
			l.f.Modem.AT(limit, "ATA")
		}
		if wait(limit, l.f.Poll/4) != nil {
			end, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
			defer stop()
			err := l.hangup(end)
			l.abort()
			return nil, errors.Join(errors.New("the modem did not answer the call"), err)
		}
	}
}

func (l *line) RejectIncomingCall(id string) error {
	if err := l.begin(id); err != nil {
		return err
	}
	defer l.abort()
	ctx, cancel := context.WithTimeout(l.ctx, 8*time.Second)
	defer cancel()
	return l.hangup(ctx)
}

func (l *line) StartMediaCall(ctx context.Context, r vowifiipc.StartCallRequest) (service.VoiceCall, error) {
	// Short codes and emergency numbers are refused here too, whatever the extension allows.
	if !dialable.MatchString(r.Callee) {
		return nil, &vowifiipc.OperationError{Kind: vowifiipc.ErrorRejected, Code: "number_refused", Layer: "voice"}
	}
	if err := l.begin(""); err != nil {
		return nil, err
	}
	limit, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	reply := l.f.Modem.AT(limit, "ATD"+r.Callee+";")
	began, seen := time.Now(), false
	for {
		list, ok := calls(l.f.Modem.AT(limit, "AT+CLCC"))
		if ok {
			for _, c := range list {
				if c.mobileTerminated {
					continue
				}
				seen = true
				if c.state == active {
					return l.connect()
				}
			}
			if len(list) == 0 && (seen || time.Since(began) > 5*l.f.Poll) && limit.Err() == nil {
				l.abort()
				cause := l.f.Modem.AT(limit, "AT+CEER")
				code := "call_rejected"
				if strings.Contains(strings.ToUpper(cause), "BUSY") {
					code = "busy"
				} else if !seen && !final.MatchString(reply) {
					code = "dial_refused"
				}
				return nil, &vowifiipc.OperationError{Kind: vowifiipc.ErrorRejected, Code: code, Layer: "voice", Detail: code}
			}
		}
		if wait(limit, l.f.Poll/2) != nil {
			end, stop := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
			defer stop()
			err := l.hangup(end)
			l.abort()
			if err != nil {
				return nil, errors.Join(voicehost.ErrIMSVoiceCancellationUnconfirmed, err)
			}
			return nil, errors.Join(voicehost.ErrIMSVoiceCancellationConfirmed, limit.Err())
		}
	}
}

// hangup ends every call of the modem and confirms that none is left.
func (l *line) hangup(ctx context.Context) error {
	for try := 0; ; try++ {
		if list, ok := calls(l.f.Modem.AT(ctx, "AT+CLCC")); ok && len(list) == 0 {
			return nil
		}
		switch try % 8 {
		case 0:
			l.f.Modem.AT(ctx, "AT+CHUP")
		case 4:
			l.f.Modem.Hangup(ctx)
		}
		if wait(ctx, l.f.Poll/4) != nil {
			return errors.New("the modem did not end the call")
		}
	}
}

func (l *line) restore(ctx context.Context) (err error) {
	if l.restoreVoice {
		_, err = l.f.Modem.Voice(ctx, false)
	}
	if l.restoreIMS {
		err = errors.Join(err, l.f.Modem.SetIMS(ctx, false))
	}
	return err
}

func (l *line) Close(ctx context.Context) error {
	l.cancel()
	select {
	case <-l.done:
	case <-ctx.Done():
	}
	l.mu.Lock()
	c := l.call
	l.call = nil
	l.mu.Unlock()
	var err error
	if c != nil {
		err = l.hangup(ctx)
		c.over()
	}
	// Even with the caller's time used up, the modem must not stay registered.
	undo, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer stop()
	err = errors.Join(err, l.restore(undo))
	log.Printf("volte: stopped, failed=%t", err != nil)
	return err
}
