// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"math"
	"testing"
)

// The tables of the standard are related to each other. This catches typing mistakes
// that a round trip with the same code on both ends would hide.
func TestG722Tables(t *testing.T) {
	sum := 0
	for _, c := range g722QMF {
		sum += c
	}
	if sum != 4096 {
		t.Errorf("QMF sum %d", sum)
	}
	for i, v := range g722ILB {
		if want := 2048 * math.Pow(2, float64(i)/32); math.Abs(float64(v)-want) > 1.5 {
			t.Errorf("ILB[%d]=%d, want %.1f", i, v, want)
		}
	}
	for i := 1; i < 30; i++ {
		hi := g722Q6[i]
		if i < 29 && g722Q6[i+1] <= hi {
			t.Errorf("Q6 does not grow at %d", i)
		}
		// Each output value sits in the middle of its decision interval (scale 8).
		mid := float64(g722Q6[i-1]+hi) / 2 * 8
		for sign, code := range map[int]int{1: g722ILP[i], -1: g722ILN[i]} {
			if got := float64(sign * g722QM6[code]); math.Abs(got-mid) > 16 {
				t.Errorf("QM6[%d]=%v, middle of the interval %v", code, got, mid)
			}
		}
	}
	// QM4: each 4-bit code covers four 6-bit ones.
	for i := 1; i < 15; i++ {
		if i == 0 || i == 15 {
			continue
		}
		mean := 0
		for k := 0; k < 4; k++ {
			mean += g722QM6[i*4+k]
		}
		if d := math.Abs(float64(mean)/4 - float64(g722QM4[i])); d > 0.06*math.Abs(float64(g722QM4[i]))+40 {
			t.Errorf("QM4[%d]=%d, mean %d", i, g722QM4[i], mean/4)
		}
	}
}

func TestG722Quality(t *testing.T) {
	for _, hz := range []float64{300, 1000, 3000, 5000, 6500} {
		in := make([]int16, 16000)
		for i := range in {
			in[i] = int16(8000 * math.Sin(2*math.Pi*hz*float64(i)/16000))
		}
		data := newG722Encoder().Encode(in)
		if len(data) != 8000 {
			t.Fatalf("%d bytes", len(data))
		}
		out := newG722Decoder().Decode(data)
		best := -99.0
		for lag := 0; lag < 40; lag++ {
			var signal, noise float64
			for i := 2000; i < 15000; i++ {
				d := float64(out[i+lag]) - float64(in[i])
				signal += float64(in[i]) * float64(in[i])
				noise += d * d
			}
			best = max(best, 10*math.Log10(signal/noise))
		}
		t.Logf("%.0f Hz: %.1f dB", hz, best)
		want := 30.0
		if hz > 4000 {
			want = 12 // only 2 bits per sample in the high band
		}
		if best < want {
			t.Errorf("%.0f Hz: %.1f dB", hz, best)
		}
	}
}
