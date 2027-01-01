// SPDX-License-Identifier: AGPL-3.0-only

package volte

import (
	"context"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"
)

const (
	// defaultUserAgent replaces MediaTek's generic "VoLTE/WFC UA" string, which some carrier
	// IMS cores reject with SIP 404 even when the device IMEI and subscriber are valid.
	defaultUserAgent = "TP-Link NX620v"
	blockedUserAgent = "VoLTE/WFC UA"
)

var (
	ecfgReply  = regexp.MustCompile(`\+ECFGGET:\s*"[^"]+"\s*,\s*"([^"]*)"`)
	copsReply  = regexp.MustCompile(`\+COPS:\s*\d+\s*,\s*2\s*,\s*"(\d{5,6})"`)
	cimiReply  = regexp.MustCompile(`(?m)^\s*(\d{15})\s*$`)
	baseECFGKV = []ecfgChange{
		{key: "voice_support", value: "1"},
		{key: "sms_support", value: "1"},
		{key: "mncmcc_pass_flag", value: "0"},
		{key: "nw_vops_rule", value: "0"},
	}
)

type ecfgChange struct {
	key, value string
}

func parseECFG(reply string) (string, bool) {
	m := ecfgReply.FindStringSubmatch(reply)
	if m == nil {
		return "", false
	}
	return m[1], true
}

func parsePLMN(cops, cimi string) string {
	if m := copsReply.FindStringSubmatch(cops); m != nil {
		return m[1]
	}
	if m := cimiReply.FindStringSubmatch(cimi); m != nil {
		return m[1][:5]
	}
	return ""
}

// knownIPsec returns the required UA_net_ipsec value for networks whose IMS profile is known.
// Unknown networks return ok=false so the modem's current SBP value is preserved until a fallback.
func knownIPsec(plmn string) (val string, ok bool) {
	switch plmn {
	case "72402", "72403", "72404": // TIM Brasil uses cleartext UDP 5060 without IPsec
		return "0", true
	case "72405", // Claro Brasil
		"72406", "72410", "72411", "72423": // Vivo Brasil
		return "1", true
	default:
		return "", false
	}
}

func (f *Factory) ecfgGet(ctx context.Context, key string) (string, bool) {
	return parseECFG(f.Modem.AT(ctx, fmt.Sprintf(`AT+ECFGGET=%q`, key)))
}

func (f *Factory) currentPLMN(ctx context.Context) string {
	cops := f.Modem.AT(ctx, "AT+COPS?")
	if plmn := parsePLMN(cops, ""); plmn != "" {
		return plmn
	}
	return parsePLMN("", f.Modem.AT(ctx, "AT+CIMI"))
}

// radioSettle returns how long to keep the radio off during AT+CFUN=4/1 so the IMS controller
// reloads NVRAM and clears cached Retry-After timers. Scales down with short Poll intervals in tests.
func (f *Factory) radioSettle() time.Duration {
	if f.Poll > 0 && f.Poll < time.Second {
		return 2 * f.Poll
	}
	return 2 * time.Second
}

// provision ensures the MediaTek modem's IMS NVRAM parameters allow VoLTE registration on the
// active SIM. It writes only keys whose current value differs, avoiding unnecessary NVRAM wear
// and radio cycles on subsequent starts.
func (f *Factory) provision(ctx context.Context) (changed bool) {
	var updates []ecfgChange
	for _, want := range baseECFGKV {
		cur, ok := f.ecfgGet(ctx, want.key)
		if ok && cur != want.value {
			updates = append(updates, want)
		}
	}
	if cur, ok := f.ecfgGet(ctx, "user_agent"); ok {
		trimmed := strings.TrimSpace(cur)
		if trimmed == "" || strings.EqualFold(trimmed, blockedUserAgent) {
			updates = append(updates, ecfgChange{key: "user_agent", value: defaultUserAgent})
		}
	}
	if cur, ok := f.ecfgGet(ctx, "UA_net_ipsec"); ok {
		if want, known := knownIPsec(f.currentPLMN(ctx)); known && cur != want {
			updates = append(updates, ecfgChange{key: "UA_net_ipsec", value: want})
		}
	}
	return f.applyECFG(ctx, updates)
}

// flipIPsec toggles UA_net_ipsec ("1" <-> "0") as a one-shot fallback when registration stalls,
// allowing unknown carriers to register regardless of whether their P-CSCF requires IPsec.
func (f *Factory) flipIPsec(ctx context.Context) (next string, changed bool) {
	cur, ok := f.ecfgGet(ctx, "UA_net_ipsec")
	if !ok {
		return "", false
	}
	switch cur {
	case "1":
		next = "0"
	case "0":
		next = "1"
	default:
		return "", false
	}
	if !f.applyECFG(ctx, []ecfgChange{{key: "UA_net_ipsec", value: next}}) {
		return "", false
	}
	return next, true
}

func (f *Factory) applyECFG(ctx context.Context, updates []ecfgChange) bool {
	if len(updates) == 0 {
		return false
	}
	applied := 0
	for _, u := range updates {
		reply := f.Modem.AT(ctx, fmt.Sprintf(`AT+ECFGSET=%q,%q`, u.key, u.value))
		if final.MatchString(reply) {
			applied++
		}
	}
	if applied == 0 {
		return false
	}
	// Cycle IMS and radio so the MediaTek IMS controller reloads NVRAM and drops any Retry-After backoff.
	f.Modem.AT(ctx, "AT+EIMSCFG=0,0,0,0,0,0")
	f.Modem.AT(ctx, "AT+CFUN=4")
	if wait(ctx, f.radioSettle()) != nil {
		// Always leave the radio back on even if the start context expired mid-cycle.
		undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		f.Modem.AT(undo, "AT+CFUN=1")
		return false
	}
	f.Modem.AT(ctx, "AT+CFUN=1")
	log.Printf("volte: updated modem IMS settings (%d changed)", applied)
	return true
}
