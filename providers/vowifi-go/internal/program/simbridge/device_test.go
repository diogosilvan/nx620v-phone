// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestChooseAT(t *testing.T) {
	for _, c := range []struct{ setting, compatible, want string }{
		{"auto", "intelbras,gx3000\x00qcom,ipq5018\x00", "Intelbras GX3000"},
		{"auto", "mediatek,mt6890\x00", "TP-Link NX620v"},
		{"auto", "", "TP-Link NX620v"},
		{"auto", "other,intelbras,gx3000-like\x00", "TP-Link NX620v"},
		{"/bin/own tool", "intelbras,gx3000\x00", "AT program"}, // an explicit program always wins
	} {
		at, name, err := chooseAT(c.setting, c.compatible)
		if err != nil || at == nil || name != c.want {
			t.Errorf("%q on %q: %q, %v; want %q", c.setting, c.compatible, name, err, c.want)
		}
	}
	if _, _, err := chooseAT("  ", ""); err == nil {
		t.Error("accepted an empty program")
	}
}

// fakeQMI imitates uqmi and the AT service: a channel exists only while the client that opened it does.
type fakeQMI struct {
	t       *testing.T
	card    *fakeSIM
	client  string
	channel bool
	broken  string // request that gets no usable answer
	calls   []string
}

func (f *fakeQMI) run(ctx context.Context, argv ...string) (string, error) {
	line := strings.Join(argv, " ")
	f.calls = append(f.calls, line)
	if f.broken != "" && strings.Contains(line, f.broken) {
		return "", nil
	}
	if argv[0] == "ubus" {
		r, err := f.card.at(ctx, regexp.MustCompile(`"at_cmd":"([^"]*)"`).FindStringSubmatch(line)[1])
		return `{"status":"success","response":"` + strings.NewReplacer("\r", `\r`, "\n", `\n`, `"`, `\"`).Replace(r) + `"}`, err
	}
	after := func(name string) string {
		for i, a := range argv[:len(argv)-1] {
			if a == name {
				return argv[i+1]
			}
		}
		return ""
	}
	if strings.Contains(line, "--get-client-id uim") {
		if f.client != "" {
			f.t.Error("a second client while the first is in use")
		}
		f.client = "7"
		return "7\n", nil
	}
	if after("--set-client-id") != "uim,"+f.client || f.client == "" {
		f.t.Errorf("wrong client: %s", line)
		return "", nil
	}
	switch {
	case after("--release-client-id") == "uim":
		f.client, f.channel = "", false
	case after("--keep-client-id") != "uim":
		f.t.Errorf("the client would be released too early: %s", line)
	case after("--uim-channel-open") == usimAID:
		f.channel = true
		return `{"channel_id":1,"sw1":144,"sw2":0}`, nil
	case after("--uim-apdu-send") != "" && f.channel:
		apdu := after("--uim-apdu-send")
		return `{"response":"` + hex.EncodeToString(f.card.card(unhex(apdu))) + `"}`, nil
	case strings.Contains(line, "--uim-channel-close"):
		f.channel = false
	}
	return "", nil
}

func TestQMISIM(t *testing.T) {
	ctx := context.Background()
	open := `AT+CCHO="` + usimAID + `"`
	f := &fakeQMI{t: t, card: &fakeSIM{}}
	q := &qmiSIM{run: f.run}
	if r, err := q.at(ctx, open); err != nil || reCCHO.FindStringSubmatch(r) == nil || reCCHO.FindStringSubmatch(r)[1] != "1" {
		t.Fatalf("open: %q, %v", r, err)
	}
	if r, err := q.at(ctx, "AT+CCHC=1"); err != nil || !strings.Contains(r, "OK") || f.client != "" || f.channel {
		t.Errorf("close: %q, %v; client %q", r, err, f.client)
	}
	// The whole authentication gives the same answer as on a modem with the AT commands.
	ask := challenge{CardID: testCard, Application: "usim", RAND: testRAND, AUTN: testAUTN}
	want, _, _, failed := (&bridge{at: (&fakeSIM{}).at, card: testCard, now: time.Now}).authenticate(ctx, ask)
	if failed != nil {
		t.Fatal(failed)
	}
	body, sw1, _, failed := (&bridge{at: q.at, card: testCard, now: time.Now}).authenticate(ctx, ask)
	if failed != nil || sw1 != 0x90 || !bytes.Equal(body, want) || f.client != "" || f.channel {
		t.Errorf("authentication: %v, sw1 %x, same answer %t, client left %q", failed, sw1, bytes.Equal(body, want), f.client)
	}
	if r, _ := q.at(ctx, `AT+CGLA=1,2,"00"`); r != "ERROR" {
		t.Errorf("sent without a channel: %q", r)
	}
	f.broken = "--uim-channel-open"
	if r, _ := q.at(ctx, open); strings.Contains(r, "CCHO") || f.client != "" {
		t.Errorf("a failed open left %q and client %q", r, f.client)
	}
	f.broken = "--get-client-id"
	if r, _ := q.at(ctx, open); r != "ERROR" {
		t.Errorf("no client: %q", r)
	}
}

// TestRealGX3000 runs only on the router: it opens and closes a SIM channel and reads the card's
// status. It authenticates nothing and prints no identifier.
func TestRealGX3000(t *testing.T) {
	if os.Getenv("MDD_REAL_GX3000") != "1" {
		t.Skip("set MDD_REAL_GX3000=1 on the router")
	}
	at, name, err := chooseAT("auto", compatible())
	if err != nil || name != "Intelbras GX3000" {
		t.Fatalf("recognized as %q, %v", name, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	id, err := (&bridge{at: at}).iccid(ctx)
	if err != nil || len(id) < 18 {
		t.Fatalf("ICCID not read: %v", err)
	}
	raw, err := at(ctx, `AT+CCHO="`+usimAID+`"`)
	m := reCCHO.FindStringSubmatch(raw)
	if err != nil || m == nil {
		t.Fatalf("channel not opened: %v", err)
	}
	status, err := at(ctx, `AT+CGLA=`+m[1]+`,10,"8`+m[1]+`F2000000"`)
	if s := reCGLA.FindStringSubmatch(status); err != nil || s == nil || !strings.HasSuffix(s[2], "9000") {
		t.Errorf("the card did not answer its status: %v", err)
	}
	if r, err := at(ctx, "AT+CCHC="+m[1]); err != nil || r != "OK" {
		t.Errorf("close: %q, %v", r, err)
	}
}
