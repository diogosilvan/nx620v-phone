// SPDX-License-Identifier: AGPL-3.0-only

package volte

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type ecfgModem struct {
	mu           sync.Mutex
	ims, voice   bool
	plmn         string
	cimi         string
	ecfg         map[string]string
	wantIPsec    string
	requireCycle bool
	cycled       bool
	cfun         int // 1 = full, 4 = airplane
	eimsOn       bool
	writes       []string
	cfunSeq      []string
	onCFUN4      func()
}

var setRE = regexp.MustCompile(`^AT\+ECFGSET="([^"]+)","([^"]*)"$`)
var getRE = regexp.MustCompile(`^AT\+ECFGGET="([^"]+)"$`)

func newECFGModem(plmn, wantIPsec string, init map[string]string) *ecfgModem {
	cp := make(map[string]string, len(init))
	for k, v := range init {
		cp[k] = v
	}
	return &ecfgModem{
		plmn:      plmn,
		ecfg:      cp,
		wantIPsec: wantIPsec,
		cfun:      1,
		eimsOn:    true,
	}
}

func (m *ecfgModem) isReadyLocked() bool {
	if !m.ims || m.cfun != 1 || !m.eimsOn {
		return false
	}
	if m.requireCycle && !m.cycled {
		return false
	}
	for _, kv := range baseECFGKV {
		if m.ecfg[kv.key] != kv.value {
			return false
		}
	}
	ua := strings.TrimSpace(m.ecfg["user_agent"])
	if ua == "" || strings.EqualFold(ua, blockedUserAgent) {
		return false
	}
	if m.wantIPsec != "" && m.ecfg["UA_net_ipsec"] != m.wantIPsec {
		return false
	}
	return true
}

func (m *ecfgModem) AT(_ context.Context, cmd string) string {
	m.mu.Lock()
	var hook func()
	switch {
	case cmd == "AT+CIREG?":
		if m.isReadyLocked() {
			m.mu.Unlock()
			return "+CIREG: 2,1,5\nOK"
		}
		m.mu.Unlock()
		return "+CIREG: 2,0,5\nOK"
	case cmd == "AT+COPS?":
		p := m.plmn
		m.mu.Unlock()
		if p == "" {
			return "+COPS: 0\nOK"
		}
		return fmt.Sprintf("+COPS: 0,2,%q,7\nOK", p)
	case cmd == "AT+CIMI":
		c := m.cimi
		m.mu.Unlock()
		if c == "" {
			return "+CME ERROR: 10"
		}
		return c + "\nOK"
	case cmd == "AT+EIMSCFG=0,0,0,0,0,0":
		m.eimsOn = false
		m.mu.Unlock()
		return "OK"
	case cmd == "AT+EIMSCFG=1,0,0,1,1,1":
		m.eimsOn = true
		m.mu.Unlock()
		return "OK"
	case cmd == "AT+CFUN=4":
		m.cfun = 4
		m.cfunSeq = append(m.cfunSeq, "4")
		hook = m.onCFUN4
		m.mu.Unlock()
		if hook != nil {
			hook()
		}
		return "OK"
	case cmd == "AT+CFUN=1":
		if m.cfun == 4 {
			m.cycled = true
		}
		m.cfun = 1
		m.cfunSeq = append(m.cfunSeq, "1")
		m.mu.Unlock()
		return "OK"
	case getRE.MatchString(cmd):
		k := getRE.FindStringSubmatch(cmd)[1]
		v, ok := m.ecfg[k]
		m.mu.Unlock()
		if !ok {
			return "+CME ERROR: 100"
		}
		return fmt.Sprintf("+ECFGGET:%q,%q\nOK", k, v)
	case setRE.MatchString(cmd):
		sub := setRE.FindStringSubmatch(cmd)
		m.ecfg[sub[1]] = sub[2]
		m.writes = append(m.writes, sub[1]+"="+sub[2])
		m.cycled = false
		m.mu.Unlock()
		return "OK"
	default:
		m.mu.Unlock()
		return "OK"
	}
}

func (m *ecfgModem) IMS(context.Context) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ims, nil
}
func (m *ecfgModem) SetIMS(_ context.Context, on bool) error {
	m.mu.Lock()
	m.ims = on
	m.mu.Unlock()
	return nil
}
func (m *ecfgModem) Answer(context.Context) string { return "" }
func (m *ecfgModem) Hangup(context.Context) string { return "" }
func (m *ecfgModem) Voice(_ context.Context, on bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	was := m.voice
	m.voice = on
	return was, nil
}

func ecfgRig(m *ecfgModem) *Factory {
	return &Factory{
		Modem:           m,
		Card:            &card{},
		Poll:            15 * time.Millisecond,
		RegisterTimeout: 400 * time.Millisecond,
		Prefix:          "p",
	}
}

func TestProvisionTIMStockToRegistered(t *testing.T) {
	m := newECFGModem("72403", "0", map[string]string{
		"voice_support":    "0",
		"sms_support":      "0",
		"mncmcc_pass_flag": "1",
		"nw_vops_rule":     "17",
		"user_agent":       "VoLTE/WFC UA",
		"UA_net_ipsec":     "1",
	})
	m.requireCycle = true

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("expected TIM registration to succeed after provisioning, got: %v", err)
	}
	defer r.Close(context.Background())

	if m.ecfg["voice_support"] != "1" || m.ecfg["sms_support"] != "1" ||
		m.ecfg["mncmcc_pass_flag"] != "0" || m.ecfg["nw_vops_rule"] != "0" ||
		m.ecfg["user_agent"] != defaultUserAgent || m.ecfg["UA_net_ipsec"] != "0" {
		t.Fatalf("unexpected final ECFG state: %#v", m.ecfg)
	}
	if len(m.cfunSeq) != 2 || m.cfunSeq[0] != "4" || m.cfunSeq[1] != "1" {
		t.Fatalf("expected single CFUN=4/1 cycle, got: %v", m.cfunSeq)
	}
}

func TestProvisionIdempotentNoRadioCycle(t *testing.T) {
	m := newECFGModem("72403", "0", map[string]string{
		"voice_support":    "1",
		"sms_support":      "1",
		"mncmcc_pass_flag": "0",
		"nw_vops_rule":     "0",
		"user_agent":       defaultUserAgent,
		"UA_net_ipsec":     "0",
	})

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("expected registration without changes, got: %v", err)
	}
	defer r.Close(context.Background())

	if len(m.writes) != 0 {
		t.Fatalf("expected zero NVRAM writes when already provisioned, got: %v", m.writes)
	}
	if len(m.cfunSeq) != 0 {
		t.Fatalf("expected zero radio cycles when already provisioned, got: %v", m.cfunSeq)
	}
}

func TestProvisionTIMToVivoSwapUpdatesOnlyIPsec(t *testing.T) {
	// Simulates swapping from TIM (UA_net_ipsec=0) to Vivo (72410) when COPS is not yet populated
	// and PLMN must come from CIMI.
	m := newECFGModem("", "1", map[string]string{
		"voice_support":    "1",
		"sms_support":      "1",
		"mncmcc_pass_flag": "0",
		"nw_vops_rule":     "0",
		"user_agent":       defaultUserAgent,
		"UA_net_ipsec":     "0",
	})
	m.cimi = "724100000000001"
	m.requireCycle = true

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("expected Vivo registration after IPsec switch, got: %v", err)
	}
	defer r.Close(context.Background())

	if len(m.writes) != 1 || m.writes[0] != "UA_net_ipsec=1" {
		t.Fatalf("expected only UA_net_ipsec=1 to be written, got: %v", m.writes)
	}
}

func TestProvisionPreservesCustomUserAgent(t *testing.T) {
	m := newECFGModem("72403", "0", map[string]string{
		"voice_support":    "1",
		"sms_support":      "1",
		"mncmcc_pass_flag": "0",
		"nw_vops_rule":     "0",
		"user_agent":       "Custom-Router-UA/1.0",
		"UA_net_ipsec":     "0",
	})

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer r.Close(context.Background())

	if m.ecfg["user_agent"] != "Custom-Router-UA/1.0" {
		t.Fatalf("custom user_agent was overwritten: %q", m.ecfg["user_agent"])
	}
	if len(m.writes) != 0 {
		t.Fatalf("expected zero writes, got: %v", m.writes)
	}
}

func TestProvisionUnknownCarrierIPsecFallback(t *testing.T) {
	// Unknown carrier 99999 starts with UA_net_ipsec=1 from modem SBP, but its P-CSCF requires 0.
	m := newECFGModem("99999", "0", map[string]string{
		"voice_support":    "1",
		"sms_support":      "1",
		"mncmcc_pass_flag": "0",
		"nw_vops_rule":     "0",
		"user_agent":       defaultUserAgent,
		"UA_net_ipsec":     "1",
	})
	m.cimi = "999990000000001"
	m.requireCycle = true

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("expected fallback flip of UA_net_ipsec to succeed, got: %v", err)
	}
	defer r.Close(context.Background())

	if m.ecfg["UA_net_ipsec"] != "0" {
		t.Fatalf("expected UA_net_ipsec flipped to 0, got: %q", m.ecfg["UA_net_ipsec"])
	}
	if len(m.writes) != 1 || m.writes[0] != "UA_net_ipsec=0" {
		t.Fatalf("expected single fallback write UA_net_ipsec=0, got: %v", m.writes)
	}
}

func TestProvisionSkipsWhenAlreadyRegistered(t *testing.T) {
	m := newECFGModem("72411", "", map[string]string{
		"voice_support":    "1",
		"sms_support":      "1",
		"mncmcc_pass_flag": "0",
		"nw_vops_rule":     "0",
		"user_agent":       "VoLTE/WFC UA",
		"UA_net_ipsec":     "0",
	})
	// Force modem to report registered immediately even with stock UA/IPsec.
	m.ims = true
	m.ecfg["user_agent"] = "Already-Working-UA"

	r, err := ecfgRig(m).Start(context.Background())
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer r.Close(context.Background())

	if len(m.writes) != 0 || len(m.cfunSeq) != 0 {
		t.Fatalf("must not touch NVRAM or radio when already registered; writes=%v cfun=%v", m.writes, m.cfunSeq)
	}
}

func TestProvisionRadioRestoredOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := newECFGModem("72403", "0", map[string]string{
		"voice_support":    "0",
		"sms_support":      "0",
		"mncmcc_pass_flag": "1",
		"nw_vops_rule":     "17",
		"user_agent":       "VoLTE/WFC UA",
		"UA_net_ipsec":     "1",
	})
	m.onCFUN4 = cancel

	f := &Factory{
		Modem:           m,
		Card:            &card{},
		Poll:            50 * time.Millisecond,
		RegisterTimeout: 400 * time.Millisecond,
		Prefix:          "c",
	}
	if _, err := f.Start(ctx); err == nil {
		t.Fatal("expected Start to fail on cancelled context")
	}
	m.mu.Lock()
	cfun := m.cfun
	m.mu.Unlock()
	if cfun != 1 {
		t.Fatalf("expected radio restored to CFUN=1 after cancel, got CFUN=%d", cfun)
	}
}

func TestParseHelpers(t *testing.T) {
	if v, ok := parseECFG("+ECFGGET:\"user_agent\",\"TP-Link NX620v\"\r\nOK\r\n"); !ok || v != "TP-Link NX620v" {
		t.Fatalf("parseECFG got (%q, %t)", v, ok)
	}
	if _, ok := parseECFG("+CME ERROR: 100"); ok {
		t.Fatal("parseECFG should reject CME ERROR")
	}
	if got := parsePLMN(`+COPS: 0,2,"72403",13`, ""); got != "72403" {
		t.Fatalf("parsePLMN COPS got %q", got)
	}
	if got := parsePLMN(`+COPS: 0,2,"310410",7`, ""); got != "310410" {
		t.Fatalf("parsePLMN 6-digit COPS got %q", got)
	}
	if got := parsePLMN(`+COPS: 0`, "724100000000001\nOK"); got != "72410" {
		t.Fatalf("parsePLMN CIMI fallback got %q", got)
	}
	if v, ok := knownIPsec("72403"); !ok || v != "0" {
		t.Fatalf("TIM IPsec expected (0, true), got (%q, %t)", v, ok)
	}
	if v, ok := knownIPsec("72410"); !ok || v != "1" {
		t.Fatalf("Vivo IPsec expected (1, true), got (%q, %t)", v, ok)
	}
	if _, ok := knownIPsec("99999"); ok {
		t.Fatal("unknown PLMN should return ok=false")
	}
}
