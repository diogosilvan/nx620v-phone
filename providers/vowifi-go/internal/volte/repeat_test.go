// SPDX-License-Identifier: AGPL-3.0-only

package volte

import (
	"context"
	"fmt"
	"testing"
	"time"
)

var readyECFG = map[string]string{"voice_support": "1", "sms_support": "1", "mncmcc_pass_flag": "0",
	"nw_vops_rule": "0", "user_agent": defaultUserAgent, "UA_net_ipsec": "0"}

// failing starts the line n times on a carrier that never registers it.
func failing(t *testing.T, f *Factory, n int) {
	t.Helper()
	for range n {
		if r, err := f.Start(context.Background()); err == nil {
			r.Close(context.Background())
			t.Fatal("the line should not register")
		}
	}
}

func quick(m *ecfgModem) *Factory {
	f := ecfgRig(m)
	f.RegisterTimeout = 200 * time.Millisecond
	return f
}

func expect(t *testing.T, m *ecfgModem, writes, radio, ipsec string) {
	t.Helper()
	if got := fmt.Sprint(m.writes); got != writes {
		t.Errorf("writes %s, want %s", got, writes)
	}
	if got := fmt.Sprint(m.cfunSeq); got != radio {
		t.Errorf("radio %s, want %s", got, radio)
	}
	if m.ecfg["UA_net_ipsec"] != ipsec || m.cfun != 1 || !m.eimsOn {
		t.Errorf("left ipsec=%s cfun=%d eims=%t", m.ecfg["UA_net_ipsec"], m.cfun, m.eimsOn)
	}
}

func TestRepeatedFailures(t *testing.T) {
	for _, c := range []struct{ name, plmn, cimi, writes, radio, ipsec string }{
		{"known carrier", "72402", "724020000000001", "[]", "[]", "0"},
		{"known carrier, wrong setting", "72411", "724110000000001", "[UA_net_ipsec=1]", "[4 1]", "1"},
		{"unknown carrier", "72477", "724770000000001", "[UA_net_ipsec=1 UA_net_ipsec=0]", "[4 1 4 1]", "0"},
		{"unknown SIM on a known network", "72411", "724770000000001", "[UA_net_ipsec=1 UA_net_ipsec=0]", "[4 1 4 1]", "0"},
		{"no coverage", "", "724770000000001", "[]", "[]", "0"},
		{"SIM not readable", "72477", "", "[]", "[]", "0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newECFGModem(c.plmn, "never", readyECFG)
			m.cimi = c.cimi
			failing(t, quick(m), 4)
			expect(t, m, c.writes, c.radio, c.ipsec)
		})
	}
}

// The modem's own value 3 registered on 724-11, so it is kept there, and put back elsewhere.
func TestOtherIPsecValue(t *testing.T) {
	for _, c := range []struct{ cimi, writes, radio, ipsec string }{
		{"724110000000001", "[]", "[]", "3"},
		{"724020000000001", "[UA_net_ipsec=0]", "[4 1]", "0"},
		{"724770000000001", "[UA_net_ipsec=0 UA_net_ipsec=3]", "[4 1 4 1]", "3"},
	} {
		m := newECFGModem("72411", "never", readyECFG)
		m.cimi, m.ecfg["UA_net_ipsec"] = c.cimi, "3"
		failing(t, quick(m), 3)
		expect(t, m, c.writes, c.radio, c.ipsec)
	}
}

// A carrier where the line already worked keeps its setting when registration stops later.
func TestNoFallbackAfterSuccess(t *testing.T) {
	m := newECFGModem("72477", "0", readyECFG)
	m.cimi = "724770000000001"
	f := quick(m)
	r, err := f.Start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r.Close(context.Background())
	m.mu.Lock()
	m.wantIPsec = "never"
	m.mu.Unlock()
	failing(t, f, 3)
	expect(t, m, "[]", "[]", "0")
}

// Another SIM gets its own attempt, and the setting is corrected again when the first returns.
func TestNewSIMStartsOver(t *testing.T) {
	m := newECFGModem("72477", "never", readyECFG)
	m.cimi = "724770000000001"
	f := quick(m)
	failing(t, f, 2)
	m.cimi = "724110000000001"
	failing(t, f, 2)
	m.cimi = "724020000000001"
	failing(t, f, 2)
	m.cimi = "724110000000001"
	failing(t, f, 2)
	expect(t, m, "[UA_net_ipsec=1 UA_net_ipsec=0 UA_net_ipsec=1 UA_net_ipsec=0 UA_net_ipsec=1]", "[4 1 4 1 4 1 4 1 4 1]", "1")
}

// A modem that accepts a setting but does not keep it must not lose its radio on every start.
func TestSettingNotKept(t *testing.T) {
	m := newECFGModem("72411", "never", readyECFG)
	m.cimi = "724110000000001"
	m.onCFUN4 = func() { m.mu.Lock(); m.ecfg["UA_net_ipsec"] = "0"; m.mu.Unlock() }
	failing(t, quick(m), 4)
	expect(t, m, "[UA_net_ipsec=1]", "[4 1]", "0")
}

// Stopping the line in the middle of the fallback leaves the radio, IMS and setting as they were.
func TestStopDuringFallback(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := newECFGModem("72477", "never", readyECFG)
	m.cimi = "724770000000001"
	m.onCFUN4 = cancel
	if _, err := quick(m).Start(ctx); err == nil {
		t.Fatal("the line should not register")
	}
	expect(t, m, "[UA_net_ipsec=1 UA_net_ipsec=0]", "[4 1 4 1]", "0")
}
