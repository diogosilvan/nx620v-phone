// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	swusim "github.com/boa-z/vowifi-go/engine/sim"
	"github.com/boa-z/vowifi-go/engine/swu/eapaka"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/agentlink"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/agentaka"
)

const (
	testCard     = "89551100000000000001"
	testIdentity = "0001010123456789@nai.epc.mnc001.mcc001.3gppnetwork.org"
)

// AUTN = (SQN^AK) || AMF || MAC, from test set 1 of 3GPP TS 35.208.
var (
	testRAND = unhex("23553cbe9637a89d218ae64dae47bf35")
	testAUTN = unhex("55f328b43577b9b94a9ffac354dfafb3")
	testAKA  = swusim.AKAResult{RES: unhex("a54211d5e3ba50bf"), CK: unhex("b40ba9a3c58b2a05bbf0d987b21bf8cb"), IK: unhex("f769bcd751044604127672711c6d3441")}
)

// provider is the real AKA client of mdd-vowifi.
type provider struct{ a *agentaka.Authenticator }

func (p provider) CalculateAKA(r, a []byte) (swusim.AKAResult, error) {
	return p.a.AuthenticateAKA(swusim.AKAAuthRequest{Application: "usim", RAND: r, AUTN: a})
}

func connect(t *testing.T, mode, token string) (provider, *fakeSIM) {
	t.Helper()
	sim := &fakeSIM{mode: mode}
	good := strings.Repeat("k", 32)
	server := httptest.NewServer(&bridge{at: sim.at, token: good, card: testCard, session: "test", now: time.Now})
	t.Cleanup(server.Close)
	if token == "" {
		token = good
	}
	a, err := agentaka.New(agentlink.BrokerClient{URL: server.URL + "/v1/agent/aka", Token: token, HTTPClient: &http.Client{}}, agentaka.Config{CardID: testCard})
	if err != nil {
		t.Fatal(err)
	}
	return provider{a}, sim
}

func challengePacket(t *testing.T) (eapaka.Packet, eapaka.Keys) {
	keys, err := eapaka.DeriveKeys(testIdentity, testAKA)
	if err != nil {
		t.Fatal(err)
	}
	p := eapaka.Packet{Code: eapaka.CodeRequest, Identifier: 5, Type: eapaka.TypeAKA, Subtype: eapaka.SubtypeChallenge, Attributes: []eapaka.Attribute{
		eapaka.FixedAttribute(eapaka.AttributeRAND, testRAND), eapaka.FixedAttribute(eapaka.AttributeAUTN, testAUTN), eapaka.MACAttribute(make([]byte, 16))}}
	raw, _ := p.MarshalBinary()
	mac, err := eapaka.CalculateMAC(keys.KAut, raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.Attributes[2] = eapaka.MACAttribute(mac)
	return p, keys
}

// A full EAP-AKA round: the simulated carrier checks RES and the signature of the answer.
func TestFullEAPAKA(t *testing.T) {
	for _, mode := range []string{"", "in parts"} {
		p, sim := connect(t, mode, "")
		request, keys := challengePacket(t)
		r, err := eapaka.BuildChallengeResponseFromProvider(testIdentity, request, p, nil)
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		raw, err := r.Response.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		if err := eapaka.VerifyMAC(keys.KAut, raw, nil); err != nil {
			t.Fatalf("the carrier would refuse the signature: %v", err)
		}
		found := false
		for _, a := range r.Response.Attributes {
			if v, _, err := a.RESValue(); err == nil && bytes.Equal(v, testAKA.RES) {
				found = true
			}
		}
		if !found || !bytes.Equal(r.Keys.MSK, keys.MSK) {
			t.Fatal("RES or keys differ from the carrier's")
		}
		// The same challenge again: the SIM asks for resynchronization and the provider must understand it.
		if x, err := p.CalculateAKA(testRAND, testAUTN); len(x.AUTS) != 14 {
			t.Fatalf("no resynchronization: %v", err)
		}
		if sim.open {
			t.Error("the SIM channel was left open")
		}
	}
}

func TestRefusals(t *testing.T) {
	forged := append([]byte(nil), testAUTN...)
	forged[15] ^= 1
	for _, c := range []struct {
		mode, token, want string
		autn              []byte
	}{{"", "", "9862", forged}, {"other profile", "", "card_mismatch", testAUTN}, {"no channel", "", "channel_unavailable", testAUTN},
		{"stuck", "", "modem_timeout", testAUTN}, {"", strings.Repeat("z", 32), "unauthorized", testAUTN}} {
		t.Run(c.want, func(t *testing.T) {
			t.Parallel()
			p, sim := connect(t, c.mode, c.token)
			_, err := p.CalculateAKA(testRAND, c.autn)
			if err == nil || !strings.Contains(fmt.Sprintf("%v %+v", err, err), c.want) {
				t.Fatalf("error = %v, want %s", err, c.want)
			}
			if sim.open {
				t.Error("the SIM channel was left open")
			}
		})
	}
}

func TestRateLimit(t *testing.T) {
	p, sim := connect(t, "", "")
	var err error
	for range maxPerMinute + 1 {
		_, err = p.CalculateAKA(testRAND, testAUTN)
	}
	if err == nil || !strings.Contains(err.Error(), "rate_limited") || sim.challenges != maxPerMinute {
		t.Fatalf("challenges=%d err=%v", sim.challenges, err)
	}
}

func TestLoadRefusesUnsafeSettings(t *testing.T) {
	token := strings.Repeat("k", 32)
	for name, c := range map[string]struct {
		url, token, core string
		ok               bool
	}{
		"valid":        {"http://127.0.0.1:39002/v1/agent/aka", token, "", true},
		"with SMS":     {"http://127.0.0.1:39002/v1/agent/aka", token, "http://127.0.0.1:39002/v1/media/providers", true},
		"not loopback": {"http://192.168.0.1:39002/v1/agent/aka", token, "", false},
		"short token":  {"http://127.0.0.1:39002/v1/agent/aka", "k", "", false},
		"other core":   {"http://127.0.0.1:39002/v1/agent/aka", token, "http://127.0.0.1:1/v1/media/providers", false},
	} {
		path := filepath.Join(t.TempDir(), "c.json")
		raw := fmt.Sprintf(`{"agent":{"broker_url":%q,"broker_token":%q,"card_id":%q},"core":{"registration_url":%q,"registration_token":%q}}`, c.url, c.token, testCard, c.core, token)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := load(path); (err == nil) != c.ok {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}
