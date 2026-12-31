package runtimehost

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost/identity"
	"github.com/boa-z/vowifi-go/runtimehost/voiceclient"
)

// testCarrier accepts REGISTERs over TCP and stays silent for the first `mute` deregistrations.
func testCarrier(t *testing.T, mute, status int) (string, chan string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	seen := make(chan string, 8)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			for r := bufio.NewReader(c); ; {
				raw, err := voiceclient.ReadSIPStreamMessage(r)
				if err != nil {
					break
				}
				req, err := voiceclient.ParseSIPRequest(raw)
				if err != nil {
					break
				}
				code := 200
				if strings.Contains(string(raw), "Expires: 0\r\n") {
					seen <- string(raw)
					if mute--; mute >= 0 {
						continue
					}
					code = status
				}
				wire, _ := voiceclient.BuildSIPResponseWire(req, code, "x", map[string]string{"P-Associated-URI": "<sip:user@ims.test>"}, nil)
				_, _ = c.Write(wire)
			}
			c.Close()
		}
	}()
	return l.Addr().String(), seen
}

func testRegister(t *testing.T, addr string) IMSRegistrationResult {
	t.Helper()
	res, err := WireIMSRegistrar{Network: "tcp", ServerAddr: addr, ContactHost: "127.0.0.1", Timeout: 5 * time.Second,
		DisableRefresh: true, DisableKeepalive: true}.RegisterIMS(context.Background(), IMSRegistrationConfig{
		DeviceID: "nx", TraceID: "nx", Profile: identity.Profile{IMSI: "001010123456789", MCC: "001", MNC: "01"}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func testClose(t *testing.T, r IMSRegistrationResult, d time.Duration) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	return r.Close(ctx)
}

func TestDeregisterIsRepeatedWhenTheFirstIsLost(t *testing.T) {
	addr, seen := testCarrier(t, 1, 200)
	if err := testClose(t, testRegister(t, addr), 4*time.Second); err != nil {
		t.Fatalf("a lost deregistration was not repeated: %v", err)
	}
	if len(seen) != 2 {
		t.Fatalf("deregistrations=%d, want 2", len(seen))
	}
}

func TestDeregisterDoesNotRepeatARefusal(t *testing.T) {
	addr, seen := testCarrier(t, 0, 403)
	if err := testClose(t, testRegister(t, addr), 4*time.Second); err == nil {
		t.Fatal("a refusal was reported as success")
	}
	if len(seen) != 1 {
		t.Fatalf("deregistrations=%d, want 1", len(seen))
	}
}

func TestDeregisterStillFailsWhenNobodyAnswers(t *testing.T) {
	addr, _ := testCarrier(t, 99, 200)
	start := time.Now()
	if err := testClose(t, testRegister(t, addr), 2*time.Second); err == nil {
		t.Fatal("silence was reported as success")
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("close took %s, past its deadline", d)
	}
}
