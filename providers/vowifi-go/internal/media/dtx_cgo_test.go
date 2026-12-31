//go:build cgo && !android

package media

import (
	"context"
	"testing"
	"time"

	"github.com/pion/rtp"
)

// In silence a phone sends one comfort-noise update every 160 ms. The listener must
// still get one frame every 20 ms, and speech afterwards must not be delayed.
func TestRemoteSilenceKeepsAudioContinuous(t *testing.T) {
	for _, codec := range []Codec{CodecAMR, CodecAMRWB} {
		t.Run(string(codec), func(t *testing.T) {
			client, server := openMediaStackPair(t)
			peer, err := server.ListenPacket(context.Background(), "udp4", "10.0.0.2:4000")
			if err != nil {
				t.Fatal(err)
			}
			defer peer.Close()
			bridge, err := Open(context.Background(), client, Config{LocalRTP: "10.0.0.1:3000", LocalRTCP: "10.0.0.1:3001",
				RemoteRTP: "10.0.0.2:4000", RemoteRTCP: "10.0.0.2:4001", Codec: codec, BufferMS: 1000})
			if err != nil {
				t.Fatal(err)
			}
			defer bridge.Close(context.Background())
			voice, err := openFrameCodec(codec, AMRNBConfig{}, AMRWBConfig{})
			if err != nil {
				t.Fatal(err)
			}
			defer voice.Close()
			sequence, stamp := uint16(1), uint32(0)
			send := func(payload []byte) {
				wire, _ := (&rtp.Packet{Header: rtp.Header{Version: 2, PayloadType: codec.PayloadType(), SequenceNumber: sequence, Timestamp: stamp, SSRC: 7}, Payload: payload}).Marshal()
				if _, err := peer.WriteTo(wire, bridge.rtpConn.LocalAddr()); err != nil {
					t.Error(err)
				}
				sequence++
			}
			speech := func(n int) {
				for range n {
					p, err := voice.EncodePCM(nonSilentPCM(8000))
					if err != nil {
						t.Error(err)
						return
					}
					send(p)
					time.Sleep(20 * time.Millisecond)
				}
			}
			kind := byte(8) // SID; bandwidth-efficient: CMR 15, F 0, FT, Q 1
			if codec == CodecAMRWB {
				kind = 9
			}
			sid := []byte{0xf0 | kind>>1, kind<<7 | 0x40, 0, 0, 0, 0, 0}
			began := time.Now()
			go func() {
				speech(10)
				for range 5 {
					send(sid)
					time.Sleep(160 * time.Millisecond)
				}
				speech(10)
			}()
			frames, gap, last := 0, time.Duration(0), time.Time{}
			end := time.After(1300 * time.Millisecond)
			for loop := true; loop; {
				select {
				case <-bridge.PCM():
					frames++
					if !last.IsZero() {
						gap = max(gap, time.Since(last))
					}
					last = time.Now()
				case <-end:
					loop = false
				}
			}
			expected := int(last.Sub(began) / FrameDuration)
			t.Logf("frames=%d expected~%d longest gap=%s", frames, expected, gap)
			if gap > 75*time.Millisecond || frames < expected-6 || frames > expected+6 {
				t.Fatal("silence is choppy")
			}
		})
	}
}
