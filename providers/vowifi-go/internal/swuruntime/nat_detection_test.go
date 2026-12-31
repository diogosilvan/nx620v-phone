package swuruntime

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	swusim "github.com/boa-z/vowifi-go/engine/sim"
	"github.com/boa-z/vowifi-go/runtimehost/identity"
	"github.com/boa-z/vowifi-go/runtimehost/simauth"
)

type testNoSIM struct{}

func (testNoSIM) AuthenticateAKA(swusim.AKAAuthRequest) (swusim.AKAResult, error) {
	return swusim.AKAResult{}, errors.New("unused")
}

// The first datagram must carry both NAT_DETECTION notifies: without them the ePDG
// may answer with bare ESP, which never crosses the NAT and which outerudp cannot read.
func TestDirectSessionAdvertisesNATDetection(t *testing.T) {
	server, err := net.ListenPacket("udp4", "127.0.0.1:4500")
	if err != nil {
		t.Skip(err)
	}
	defer server.Close()
	profile := identity.Profile{IMSI: "001010123456789", MCC: "001", MNC: "01"}
	prepared, err := PrepareIdentity(IdentityConfig{DeviceID: "nx", Profile: profile, EPDGAddress: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	go StartSession(ctx, SessionConfig{LineID: "nx", DeviceID: "nx", TraceID: "nx", SIMProvider: simauth.NewAKAHostProvider(testNoSIM{}, nil), Prepared: prepared,
		Profile: profile, EffectiveFamily: "v4", IMSAPN: "ims", IDRMode: "apn", IKETimeout: 2 * time.Second, SIPTimeout: time.Second, CloseTimeout: time.Second})
	buffer := make([]byte, 4096)
	_ = server.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, _, err := server.ReadFrom(buffer)
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range [][]byte{{1, 0, 0x40, 0x04}, {1, 0, 0x40, 0x05}} {
		if !bytes.Contains(buffer[:n], kind) {
			t.Errorf("IKE_SA_INIT lacks notify %x", kind[2:])
		}
	}
}
