// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/volte"
)

// radio is a modem and its sound card. The other party returns the audio like an echo.
type radio struct {
	mu                 sync.Mutex
	ims, voice, opened bool
	state              string // CLCC direction and state: "1,4" ringing, "0,2" dialing, "0,0" or "1,0" talking
	remote             string // what an outgoing call finds: "answers", "busy", "rings"
	needATA            bool
	keys               []string
	cmds               []string
	echo               chan []byte
}

func (r *radio) AT(_ context.Context, c string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c != "AT+CLCC" && c != "AT+CIREG?" {
		r.cmds = append(r.cmds, c)
	}
	switch {
	case c == "AT+CIREG?":
		if r.ims {
			return "+CIREG: 2,1,5\r\nOK\r\n"
		}
		return "+CIREG: 2,0\r\nOK\r\n"
	case c == "AT+CLCC" && r.state != "":
		return "+CLCC: 1," + r.state + `,20,0,"+5511912345678",145,,,0` + "\r\nOK\r\n"
	case c == "ATA" && r.state == "1,4":
		r.state = "1,0"
	case strings.HasPrefix(c, "ATD"):
		switch r.remote {
		case "answers":
			r.state = "0,2"
			time.AfterFunc(300*time.Millisecond, func() { r.set("0,0") })
		case "busy":
			r.state = "0,2"
			time.AfterFunc(300*time.Millisecond, func() { r.set("") })
		case "rings":
			r.state = "0,3"
		}
	case c == "AT+CEER":
		return "+CEER: 17,CM_USER_BUSY\r\nOK\r\n"
	case c == "AT+CHUP":
		r.state = ""
	case strings.HasPrefix(c, "AT+VTS="):
		r.keys = append(r.keys, c[7:])
	}
	return "OK\r\n"
}
func (r *radio) set(s string) { r.mu.Lock(); r.state = s; r.mu.Unlock() }
func (r *radio) get() string  { r.mu.Lock(); defer r.mu.Unlock(); return r.state }
func (r *radio) idle() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.state == "" && !r.opened
}
func (r *radio) IMS(context.Context) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ims, nil
}
func (r *radio) SetIMS(_ context.Context, on bool) error {
	r.mu.Lock()
	r.ims = on
	r.mu.Unlock()
	return nil
}
func (r *radio) Answer(context.Context) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.state == "1,4" && !r.needATA {
		r.state = "1,0"
	}
	return ""
}
func (r *radio) Hangup(context.Context) string { r.set(""); return "" }
func (r *radio) Voice(_ context.Context, on bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	was := r.voice
	r.voice = on
	return was, nil
}
func (r *radio) Open() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.opened {
		return fmt.Errorf("the card is in use")
	}
	r.opened, r.echo = true, make(chan []byte, 50)
	return nil
}
func (r *radio) Close() { r.mu.Lock(); r.opened = false; r.mu.Unlock() }
func (r *radio) Read(b []byte) error {
	time.Sleep(19 * time.Millisecond)
	r.mu.Lock()
	voice := r.voice
	r.mu.Unlock()
	clear(b)
	select {
	case f := <-r.echo:
		if voice {
			copy(b, f)
		}
	default:
	}
	return nil
}
func (r *radio) Write(b []byte) error {
	time.Sleep(19 * time.Millisecond)
	select {
	case r.echo <- append([]byte(nil), b...):
	default:
	}
	return nil
}

func volteLine(t *testing.T, r *radio, codec string) (*phone, string) {
	url, token := lineEngine(t, &volte.Factory{Modem: r, Card: r, Poll: 100 * time.Millisecond, RegisterTimeout: 5 * time.Second, Prefix: "t"})
	server := startRamal(t, url, token)
	p := newPhone(t, server, codec)
	p.register(secret)
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ims || !r.voice {
		t.Fatal("the line is up without VoLTE or without the voice path")
	}
	return p, server
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

func TestVolteIncoming(t *testing.T) {
	for _, codec := range []string{"G722", "PCMA"} {
		t.Run(codec, func(t *testing.T) {
			t.Parallel()
			r := &radio{needATA: codec == "PCMA"}
			p, _ := volteLine(t, r, codec)
			for round := range 2 { // the card must be free again for the second call
				r.set("1,4")
				invite := p.next("INVITE ")
				if !strings.Contains(field(invite, "From"), "11912345678") {
					t.Error("the caller's number is missing")
				}
				if r.get() != "1,4" {
					t.Fatal("answered before the phone did")
				}
				p.answer(invite, "200 OK", p.sdp("sendrecv"))
				p.next("ACK ")
				ctx, stop := context.WithCancel(context.Background())
				p.speak(ctx, invite, 1000)
				time.Sleep(3 * time.Second)
				if s := p.tone(1000); s < 0.7 {
					t.Errorf("call %d: sound %.0f%%", round+1, s*100)
				}
				r.set("") // the other party hangs up
				p.answer(p.next("BYE "), "200 OK", "")
				stop()
				until(t, "the sound card stayed open", r.idle)
			}
		})
	}
}

func TestVolteCallerGivesUpAndDecline(t *testing.T) {
	t.Parallel()
	r := &radio{}
	p, _ := volteLine(t, r, "PCMA")
	r.set("1,4")
	invite := p.next("INVITE ")
	p.answer(invite, "180 Ringing", "")
	time.Sleep(300 * time.Millisecond)
	r.set("")
	p.answer(p.next("CANCEL "), "200 OK", "")
	p.answer(invite, "487 Request Terminated", "")
	time.Sleep(time.Second)
	r.set("1,4")
	p.answer(p.next("INVITE "), "603 Decline", "")
	until(t, "a declined call keeps ringing", r.idle)
}

func TestVolteOutgoing(t *testing.T) {
	t.Parallel()
	r := &radio{remote: "answers"}
	p, _ := volteLine(t, r, "G722")
	id, uri := p.dial("987654321")
	ok := p.next(" 200 ")
	tag := toTag.FindStringSubmatch(field(ok, "To"))[1]
	p.write(p.request("ACK", uri, id, tag, "", ""))
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	p.speak(ctx, ok, 1000)
	time.Sleep(3 * time.Second)
	if s := p.tone(1000); s < 0.7 {
		t.Errorf("sound %.0f%%", s*100)
	}
	p.write(p.request("INFO", uri, id, tag, "Content-Type: application/dtmf-relay\r\n", "Signal=#\r\nDuration=160\r\n"))
	p.next(" 200 ")
	until(t, "the key was not sent", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return strings.Join(r.keys, "") == "#" })
	p.write(p.request("BYE", uri, id, tag, "", ""))
	p.next(" 200 ")
	until(t, "the modem call was not ended", r.idle)
	r.mu.Lock()
	defer r.mu.Unlock()
	if all := strings.Join(r.cmds, " "); strings.Count(all, "ATD") != 1 || !strings.Contains(all, "ATD+5511987654321;") {
		t.Error("dialed more than once, or the wrong number")
	}
}

func TestVolteOutgoingFailures(t *testing.T) {
	t.Run("busy", func(t *testing.T) {
		t.Parallel()
		r := &radio{remote: "busy"}
		p, _ := volteLine(t, r, "PCMA")
		p.dial("11987654321")
		if m := p.next("SIP/2.0 4"); !strings.Contains(m, " 486 ") {
			t.Error(m)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		t.Parallel()
		r := &radio{remote: "rings"}
		p, _ := volteLine(t, r, "PCMA")
		p.cseq += 10
		id, uri := "canc", "sip:11987654321@"+p.server
		p.write(p.request("INVITE", uri, id, "", "Content-Type: application/sdp\r\n", p.sdp("sendrecv")))
		c := p.next(" 401 ")
		invite := p.request("INVITE", uri, id, "", "Content-Type: application/sdp\r\n"+p.auth(c, "INVITE", uri, secret), p.sdp("sendrecv"))
		p.write(invite)
		until(t, "never dialed", func() bool { return r.get() == "0,3" })
		p.write(fmt.Sprintf("CANCEL %s SIP/2.0\r\nVia: %s\r\nMax-Forwards: 70\r\nFrom: %s\r\nTo: %s\r\nCall-ID: %s\r\nCSeq: %d CANCEL\r\nContent-Length: 0\r\n\r\n",
			uri, field(invite, "Via"), field(invite, "From"), field(invite, "To"), id, p.cseq))
		p.next(" 487 ")
		until(t, "the modem keeps calling", r.idle)
	})
	t.Run("emergency", func(t *testing.T) {
		t.Parallel()
		r := &radio{remote: "answers"}
		p, _ := volteLine(t, r, "PCMA")
		p.dial("190")
		p.next(" 403 ")
		r.mu.Lock()
		defer r.mu.Unlock()
		if strings.Contains(strings.Join(r.cmds, " "), "ATD") {
			t.Error("dialed")
		}
	})
}
