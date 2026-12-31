package ims

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost"
	"github.com/boa-z/vowifi-go/runtimehost/identity"
	"github.com/boa-z/vowifi-go/runtimehost/voiceclient"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/imssec"
)

func TestDeregisterFollowsTS24229(t *testing.T) {
	t.Run("accepted", func(t *testing.T) { testStrictDeregister(t, false, 0) })
	t.Run("challenged", func(t *testing.T) { testStrictDeregister(t, true, 0) })
}

// Renewals challenged with a new SA each time, then the deregistration over the last one.
func TestRenewalFollowsTS24229(t *testing.T) { testStrictDeregister(t, true, 3) }

func testStrictDeregister(t *testing.T, challenge bool, renewals int) {
	clientStack, serverStack := openStackPair(t)
	key := bytes.Repeat([]byte{0x42}, 16)
	initial, err := serverStack.ListenPacket(context.Background(), "udp4", "10.0.0.2:5060")
	if err != nil {
		t.Fatal(err)
	}
	defer initial.Close()
	protected, err := serverStack.ListenPacket(context.Background(), "udp4", "10.0.0.2:5063")
	if err != nil {
		t.Fatal(err)
	}
	defer protected.Close()
	_ = initial.SetDeadline(time.Now().Add(5 * time.Second))
	_ = protected.SetDeadline(time.Now().Add(5 * time.Second))
	serverDone := make(chan error, 1)
	renewed200 := make(chan struct{}, 8)
	clientAgreementSeen := make(chan voiceclient.SecurityAgreement, 1)
	go func() {
		buffer := make([]byte, 65535)
		size, source, err := initial.ReadFrom(buffer)
		if err != nil {
			serverDone <- err
			return
		}
		request, err := voiceclient.ParseSIPRequest(buffer[:size])
		if err != nil || request.Method != "REGISTER" {
			serverDone <- errors.Join(err, errors.New("missing initial REGISTER"))
			return
		}
		clients := voiceclient.ParseSecurityAgreements([]string{firstHeader(request.Headers, "Security-Client")})
		if len(clients) != 1 {
			serverDone <- fmt.Errorf("Security-Client count=%d, want 1", len(clients))
			return
		}
		clientAgreement := clients[0]
		serverProtector, err := imssec.New(imssec.Config{
			LocalAddress: netip.MustParseAddr("10.0.0.2"), RemoteAddress: netip.MustParseAddr("10.0.0.1"),
			LocalPort: 5063, RemotePort: uint16(clientAgreement.PortClient),
			SPIClient: 2002, SPIServer: clientAgreement.SPIClient,
			Authentication: "hmac-sha-1-96", Encryption: "null", IntegrityKey: key,
		})
		if err != nil {
			serverDone <- err
			return
		}
		if err := serverStack.SetPacketProtector(serverProtector); err != nil {
			serverDone <- err
			return
		}
		clientAgreementSeen <- clientAgreement
		nonce := base64.StdEncoding.EncodeToString(append(bytes.Repeat([]byte{0x11}, 16), bytes.Repeat([]byte{0x22}, 16)...))
		wire, err := voiceclient.BuildSIPResponseWire(request, 401, "Unauthorized", map[string]string{
			"WWW-Authenticate": `Digest realm="ims.test", nonce="` + nonce + `", algorithm=AKAv1-MD5, qop="auth"`,
			"Security-Server":  "ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=2001;spi-s=2002;port-c=5062;port-s=5063;prot=esp;mod=trans",
		}, nil)
		if err == nil {
			_, err = initial.WriteTo(wire, source)
		}
		if err != nil {
			serverDone <- err
			return
		}
		answer := func(code int, reason string, headers map[string]string) error {
			wire, err := voiceclient.BuildSIPResponseWire(request, code, reason, headers, nil)
			if err == nil {
				_, err = protected.WriteTo(wire, source)
			}
			return err
		}
		read := func() error {
			size, source, err = protected.ReadFrom(buffer)
			if err == nil {
				request, err = voiceclient.ParseSIPRequest(buffer[:size])
			}
			return err
		}
		ok := map[string]string{"P-Associated-URI": "<sip:user@ims.test>"}
		if err = errors.Join(read(), answer(200, "OK", ok)); err != nil {
			serverDone <- err
			return
		}
		lastAuth := firstHeader(request.Headers, "Authorization")
		// A strict P-CSCF: TS 24.229 5.1.1.4.2 d) and 5.1.1.6.2 d).
		previous, server := clientAgreement, 2001
		for round := 0; ; round++ {
			if err = read(); err != nil {
				serverDone <- fmt.Errorf("round %d: %w", round, err)
				return
			}
			last := round == renewals
			offer := voiceclient.ParseSecurityAgreements([]string{firstHeader(request.Headers, "Security-Client")})
			if len(offer) != 1 || (firstHeader(request.Headers, "Expires") == "0") != last ||
				offer[0].SPIClient == previous.SPIClient || offer[0].SPIServer == previous.SPIServer ||
				offer[0].PortClient == previous.PortClient || offer[0].PortServer != previous.PortServer ||
				firstHeader(request.Headers, "Authorization") == "" || !strings.Contains(firstHeader(request.Headers, "Security-Verify"), fmt.Sprintf("spi-c=%d;", server)) {
				_ = answer(500, "Server Internal Error", nil)
				serverDone <- fmt.Errorf("round %d breaks TS 24.229: %+v", round, request.Headers)
				return
			}
			if !challenge {
				serverDone <- answer(200, "OK", ok)
				return
			}
			lastAuth = firstHeader(request.Headers, "Authorization")
			server += 1000
			again := base64.StdEncoding.EncodeToString(append(bytes.Repeat([]byte{byte(0x33 + round)}, 16), bytes.Repeat([]byte{0x44}, 16)...))
			if err = answer(401, "Unauthorized", map[string]string{
				"WWW-Authenticate": `Digest realm="ims.test", nonce="` + again + `", algorithm=AKAv1-MD5, qop="auth"`,
				"Security-Server":  fmt.Sprintf("ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=%d;spi-s=%d;port-c=5062;port-s=5063;prot=esp;mod=trans", server, server+1),
			}); err != nil {
				serverDone <- err
				return
			}
			time.Sleep(50 * time.Millisecond) // let the 401 leave under the old association
			renewed, err := imssec.New(imssec.Config{
				LocalAddress: netip.MustParseAddr("10.0.0.2"), RemoteAddress: netip.MustParseAddr("10.0.0.1"),
				LocalPort: 5063, RemotePort: uint16(offer[0].PortClient), SPIClient: uint32(server + 1), SPIServer: offer[0].SPIClient,
				Authentication: "hmac-sha-1-96", Encryption: "null", IntegrityKey: key,
			})
			if err == nil {
				err = serverStack.SetPacketProtector(renewed)
			}
			if err = errors.Join(err, read()); err != nil {
				serverDone <- fmt.Errorf("round %d, answer to 401: %w", round, err)
				return
			}
			repeated := voiceclient.ParseSecurityAgreements([]string{firstHeader(request.Headers, "Security-Client")})
			if len(repeated) != 1 || repeated[0].SPIClient != offer[0].SPIClient || firstHeader(request.Headers, "Authorization") == lastAuth ||
				!strings.Contains(firstHeader(request.Headers, "Security-Verify"), fmt.Sprintf("spi-c=%d;", server)) {
				_ = answer(500, "Server Internal Error", nil)
				serverDone <- fmt.Errorf("bad challenge answer: %+v", request.Headers)
				return
			}
			if err = answer(200, "OK", ok); err != nil {
				serverDone <- err
				return
			}
			previous = offer[0]
			if last {
				break
			}
			renewed200 <- struct{}{}
		}
		serverDone <- nil
	}()

	registrar, err := NewRegistrar(clientStack, runtimehost.WireIMSRegistrar{
		Network: "udp4", ServerAddr: "10.0.0.2:5060", ContactHost: "10.0.0.1",
		Expires: 600, DisableRefresh: renewals == 0, RefreshInterval: 400 * time.Millisecond, DisableKeepalive: true, Timeout: 2 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	result, err := registrar.RegisterIMS(context.Background(), runtimehost.IMSRegistrationConfig{
		DeviceID: "device-security", TraceID: "trace-security", SIM: securityAKAProvider{key: key},
		Profile: identity.Profile{IMSI: "001010123456789", MCC: "001", MNC: "01"},
		Prepared: &identity.PreparedSession{IMSIdentity: identity.IMSIdentityResolution{
			IMPI: "user@ims.test", IMPU: "sip:user@ims.test", Domain: "ims.test",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	clientAgreement := <-clientAgreementSeen
	if !result.Registered || result.Binding.SecurityPlan.SPIClient != clientAgreement.SPIClient ||
		result.Binding.SecurityPlan.SPIServer != 2002 || result.Binding.SecurityPlan.PortClient != clientAgreement.PortClient ||
		result.Binding.SecurityPlan.PortServer != 5063 || result.Binding.ContactURI != fmt.Sprintf("sip:user@10.0.0.1:%d", clientAgreement.PortServer) {
		t.Fatalf("security registration=%+v", result)
	}
	for range renewals {
		select {
		case <-renewed200:
		case err := <-serverDone:
			t.Fatal(err)
		case <-time.After(4 * time.Second):
			t.Fatal("no renewal")
		}
	}
	time.Sleep(100 * time.Millisecond)
	closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	closeErr := result.Close(closeCtx)
	if err := errors.Join(<-serverDone, closeErr); err != nil {
		t.Fatal(err)
	}
}
