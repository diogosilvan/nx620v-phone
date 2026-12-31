//go:build cgo

package media

import (
	"encoding/binary"
	"math"
	"testing"
)

// power returns the energy of one frequency (Goertzel) relative to the total.
func share(samples []int16, hz, rate float64) float64 {
	var re, im, total float64
	for i, s := range samples {
		v := float64(s)
		re += v * math.Cos(2*math.Pi*hz*float64(i)/rate)
		im += v * math.Sin(2*math.Pi*hz*float64(i)/rate)
		total += v * v
	}
	return 2 * (re*re + im*im) / (total * float64(len(samples)))
}

// A 5.5 kHz tone only exists above the 4 kHz limit of 8 kHz audio.
func TestWideCodecKeepsHighFrequencies(t *testing.T) {
	codec, err := openAMRWBCodec(AMRWBConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer codec.Close()
	codec.(wideCodec).SetWide(true)
	var got []int16
	for frame := 0; frame < 50; frame++ {
		pcm := make([]byte, WidePCMFrameBytes)
		for i := 0; i < WidePCMFrameBytes/2; i++ {
			v := 8000 * math.Sin(2*math.Pi*5500*float64(frame*WidePCMFrameBytes/2+i)/WideSampleRate)
			binary.LittleEndian.PutUint16(pcm[i*2:], uint16(int16(v)))
		}
		payload, err := codec.EncodePCM(pcm)
		if err != nil {
			t.Fatal(err)
		}
		out, err := codec.DecodeRTP(payload)
		if err != nil || len(out) != WidePCMFrameBytes {
			t.Fatalf("len=%d err=%v", len(out), err)
		}
		if frame >= 10 {
			got = append(got, unpackSamples(out, nil)...)
		}
	}
	if s := share(got, 5500, WideSampleRate); s < 0.7 {
		t.Fatalf("5.5 kHz carries only %.0f%% of the energy", s*100)
	}
}
