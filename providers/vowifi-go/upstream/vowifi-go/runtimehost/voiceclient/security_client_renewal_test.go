package voiceclient

import (
	"context"
	"testing"
)

// The renewal must also offer new parameters, and keep them only if it was challenged.
func TestRefreshOffersNewSecurityParameters(t *testing.T) {
	const old = "ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=101;spi-s=102;port-c=5062;port-s=5063"
	ok := RegisterResponse{StatusCode: 200, Reason: "OK"}
	challenge := RegisterResponse{StatusCode: 401, Headers: map[string][]string{
		"WWW-Authenticate": {`Digest realm="ims.example", nonce="n2", algorithm=MD5, qop="auth"`},
		"Security-Server":  {"ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=701;spi-s=702;port-c=5068;port-s=5069"},
	}}
	for name, responses := range map[string][]RegisterResponse{"accepted": {ok}, "challenged": {challenge, ok}} {
		transport := &fakeRegisterTransport{responses: responses}
		s := RegisterSession{Transport: transport, RegistrarURI: "sip:ims.example", ContactURI: "sip:user@192.0.2.10:5063", CallID: "c", CNonce: "x",
			Profile: IMSProfile{IMPI: "impi@example", IMPU: "sip:user@example", Domain: "example"}}
		r, err := s.Refresh(context.Background(), RefreshRequest{CSeq: 3, Binding: RegistrationBinding{ContactURI: s.ContactURI, SecurityClient: old,
			SecurityVerify: []string{"ipsec-3gpp;alg=hmac-sha-1-96;ealg=null;spi-c=501;spi-s=502;port-c=5064;port-s=5065"}}})
		if err != nil || !r.Refreshed {
			t.Fatal(name, err)
		}
		offers := ParseSecurityAgreements([]string{transport.requests[0].Headers["Security-Client"]})
		if len(offers) != 1 || offers[0].SPIClient == 101 || offers[0].SPIServer == 102 || offers[0].PortClient == 5062 || offers[0].PortServer != 5063 {
			t.Fatalf("%s: offer=%+v", name, offers)
		}
		want := old
		if name == "challenged" {
			want = transport.requests[0].Headers["Security-Client"]
			if transport.requests[1].Headers["Security-Client"] != want {
				t.Fatal("the answer to a challenge must repeat the offer")
			}
		}
		if r.Binding.SecurityClient != want {
			t.Fatalf("%s: binding=%s, want %s", name, r.Binding.SecurityClient, want)
		}
	}
}
