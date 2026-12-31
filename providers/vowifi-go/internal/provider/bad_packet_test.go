// SPDX-License-Identifier: AGPL-3.0-only

package provider

import (
	"context"
	"errors"
	"fmt"
	"testing"

	upstreamswu "github.com/boa-z/vowifi-go/engine/swu"
	"github.com/boa-z/vowifi-go/engine/swu/esp"
)

type scriptedPackets struct {
	fakePacketSession
	errs []error
}

func (s *scriptedPackets) ReadInnerPacket(context.Context) (upstreamswu.PacketTunnelPacket, error) {
	if len(s.errs) == 0 {
		return upstreamswu.PacketTunnelPacket{Payload: []byte{0x45}}, nil
	}
	err := s.errs[0]
	s.errs = s.errs[1:]
	return upstreamswu.PacketTunnelPacket{}, err
}

// Networks duplicate, delay and damage datagrams. RFC 4303, 3.4: discard such a packet and go on.
func TestReceiveDiscardsBadPackets(t *testing.T) {
	session := &Session{base: &scriptedPackets{errs: []error{esp.ErrReplay, fmt.Errorf("%w: icv mismatch", esp.ErrInvalidPacket),
		upstreamswu.ErrUnsupportedInnerPacket}}}
	if packet, err := session.Receive(t.Context()); err != nil || len(packet) != 1 {
		t.Fatalf("one bad packet ended the tunnel: %v", err)
	}
}

func TestReceiveReportsTunnelFailures(t *testing.T) {
	for _, want := range []error{upstreamswu.ErrPacketTunnelClosed, upstreamswu.ErrChildSARetirement,
		errors.Join(upstreamswu.ErrChildSARetirement, esp.ErrReplay)} {
		session := &Session{base: &scriptedPackets{errs: []error{want}}}
		if _, err := session.Receive(t.Context()); !errors.Is(err, want) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
}
