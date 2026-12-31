// SPDX-License-Identifier: AGPL-3.0-only

package volte

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

type modem struct {
	mu                            sync.Mutex
	ims, voice                    bool
	neverRegisters, noVoice, deaf bool
	lateSwitch                    bool // the switch still reads off after it was turned on
	state                         string
	dialed                        int
}

func (m *modem) AT(_ context.Context, c string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case m.deaf:
		return "timeout"
	case c == "AT+CIREG?" && m.ims && !m.neverRegisters:
		return "+CIREG: 2,1,5\nOK"
	case c == "AT+CIREG?":
		return "+CIREG: 2,0,5\nOK"
	case c == "AT+CLCC" && m.state != "":
		return "+CLCC: 1," + m.state + ",20,0,\"+5511912345678\",145,,,0\nOK"
	case strings.HasPrefix(c, "ATD"):
		m.dialed++
	case c == "AT+CHUP":
		m.state = ""
	}
	return "OK"
}
func (m *modem) set(s string) { m.mu.Lock(); m.state = s; m.mu.Unlock() }
func (m *modem) IMS(context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ims && !m.lateSwitch, nil
}
func (m *modem) SetIMS(_ context.Context, on bool) error {
	m.mu.Lock()
	m.ims = on
	m.mu.Unlock()
	return nil
}
func (m *modem) Answer(context.Context) string { m.set("1,0"); return "" }
func (m *modem) Hangup(context.Context) string { m.set(""); return "" }
func (m *modem) Voice(_ context.Context, on bool) (bool, error) {
	if m.noVoice {
		return false, errors.New("no reply")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.voice
	m.voice = on
	return was, nil
}

type card struct {
	mu     sync.Mutex
	open   bool
	broken bool
}

func (c *card) Open() error {
	if c.broken {
		return errors.New("no card")
	}
	c.mu.Lock()
	c.open = true
	c.mu.Unlock()
	return nil
}
func (c *card) Close()             { c.mu.Lock(); c.open = false; c.mu.Unlock() }
func (c *card) Read([]byte) error  { time.Sleep(20 * time.Millisecond); return nil }
func (c *card) Write([]byte) error { time.Sleep(20 * time.Millisecond); return nil }

func rig(m *modem, c *card) *Factory {
	return &Factory{Modem: m, Card: c, Poll: 20 * time.Millisecond, RegisterTimeout: 300 * time.Millisecond, Prefix: "t"}
}

// Whatever happens, the modem goes back to the state it had before the line.
func TestRestore(t *testing.T) {
	for name, m := range map[string]*modem{
		"normal": {}, "does not register": {neverRegisters: true}, "no voice path": {noVoice: true}, "already on": {ims: true, voice: true},
		"switch read late": {lateSwitch: true}, "already on, read late": {ims: true, voice: true, lateSwitch: true},
	} {
		was := m.ims
		r, err := rig(m, &card{}).Start(context.Background())
		if (err != nil) != (m.neverRegisters || m.noVoice) {
			t.Error(name, err)
		}
		if err == nil {
			expired, cancel := context.WithCancel(context.Background())
			cancel() // even without any time left
			_ = r.Close(expired)
		}
		if m.ims != was || m.voice != was {
			t.Errorf("%s: ims=%t voice=%t", name, m.ims, m.voice)
		}
	}
}

func start(t *testing.T, m *modem, c *card) *line {
	r, err := rig(m, c).Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(context.Background()) })
	return r.(*line)
}

func ringing(t *testing.T, l *line, m *modem) string {
	m.set("1,4")
	for range 100 {
		if p, ok := l.PendingIncomingCall(); ok {
			return p.CallID
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the call did not show up")
	return ""
}

func TestCardFailureEndsTheCall(t *testing.T) {
	m := &modem{}
	l := start(t, m, &card{broken: true})
	if _, err := l.AnswerIncomingCall(context.Background(), ringing(t, l, m), 200); err == nil || m.state != "" {
		t.Error("a call without audio stayed open")
	}
	if err := l.begin(""); err != nil {
		t.Error("the line stayed busy:", err)
	}
}

// A silent modem must neither end a call nor report one that is gone.
func TestSilentModem(t *testing.T) {
	m, c := &modem{}, &card{}
	l := start(t, m, c)
	v, err := l.AnswerIncomingCall(context.Background(), ringing(t, l, m), 200)
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.deaf = true
	m.mu.Unlock()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-v.(*call).RemoteEnded():
		t.Fatal("the call was dropped")
	default:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err = v.End(ctx); err == nil {
		t.Error("reported an end that the modem did not confirm")
	}
	m.mu.Lock()
	m.deaf = false
	m.mu.Unlock()
	if _, err = v.End(context.Background()); err != nil || c.open {
		t.Error("the second attempt failed:", err)
	}
}

func TestRefusedNumbers(t *testing.T) {
	m := &modem{}
	l := start(t, m, &card{})
	for _, n := range []string{"190", "112", "911", "*100#", "+5511987654321;H", "11987654321 ", ""} {
		if _, err := l.StartMediaCall(context.Background(), vowifiipc.StartCallRequest{Callee: n}); err == nil {
			t.Error("accepted", n)
		}
	}
	if m.dialed != 0 {
		t.Error("dialed")
	}
}

// The replies are the ones of the NX620v firmware.
func TestSwitchAccepted(t *testing.T) {
	const reply = "Set ims switch to 1, result is 0.\n!!!You may reboot modem to take ims switch effect!!!\n"
	if !SwitchAccepted(reply, true) || SwitchAccepted(reply, false) {
		t.Error("misread an accepted request")
	}
	for _, r := range []string{"", "Set ims switch to 1, result is -1.", "Set ims switch to 1, result is 2."} {
		if SwitchAccepted(r, true) {
			t.Errorf("accepted %q", r)
		}
	}
}
