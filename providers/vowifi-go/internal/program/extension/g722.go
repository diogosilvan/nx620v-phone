// SPDX-License-Identifier: AGPL-3.0-only

package extension

// G.722 at 64 kbit/s (mode 1) in integer arithmetic, as in ITU-T Recommendation G.722.
// Each byte carries two 16 kHz samples: 6 bits of the low band and 2 of the high one.

type g722Band struct {
	s, sp, sz, nb, det int
	r, p, a, ap        [3]int
	d, b, bp           [7]int
}

type g722Encoder struct {
	low, high g722Band
	x         [24]int
}

type g722Decoder struct {
	low, high g722Band
	x         [24]int
}

var (
	g722QMF = [12]int{3, -11, 12, 32, -210, 951, 3876, -805, 362, -156, 53, -11}
	g722Q6  = [32]int{0, 35, 72, 110, 150, 190, 233, 276, 323, 370, 422, 473, 530, 587, 650, 714,
		786, 858, 940, 1023, 1121, 1219, 1339, 1458, 1612, 1765, 1980, 2195, 2557, 2919, 0, 0}
	g722ILN = [32]int{0, 63, 62, 31, 30, 29, 28, 27, 26, 25, 24, 23, 22, 21, 20, 19, 18, 17, 16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 0}
	g722ILP = [32]int{0, 61, 60, 59, 58, 57, 56, 55, 54, 53, 52, 51, 50, 49, 48, 47, 46, 45, 44, 43, 42, 41, 40, 39, 38, 37, 36, 35, 34, 33, 32, 0}
	g722WL  = [8]int{-60, -30, 58, 172, 334, 538, 1198, 3042}
	g722RL4 = [16]int{0, 7, 6, 5, 4, 3, 2, 1, 7, 6, 5, 4, 3, 2, 1, 0}
	g722ILB = [32]int{2048, 2093, 2139, 2186, 2233, 2282, 2332, 2383, 2435, 2489, 2543, 2599, 2656, 2714, 2774, 2834,
		2896, 2960, 3025, 3091, 3158, 3228, 3298, 3371, 3444, 3520, 3597, 3676, 3756, 3838, 3922, 4008}
	g722QM4 = [16]int{0, -20456, -12896, -8968, -6288, -4240, -2584, -1200, 20456, 12896, 8968, 6288, 4240, 2584, 1200, 0}
	g722QM2 = [4]int{-7408, -1616, 7408, 1616}
	g722QM6 = [64]int{
		-136, -136, -136, -136, -24808, -21904, -19008, -16704, -14984, -13512, -12280, -11192, -10232, -9360, -8576, -7856,
		-7192, -6576, -6000, -5456, -4944, -4464, -4008, -3576, -3168, -2776, -2400, -2032, -1688, -1360, -1040, -728,
		24808, 21904, 19008, 16704, 14984, 13512, 12280, 11192, 10232, 9360, 8576, 7856, 7192, 6576, 6000, 5456,
		4944, 4464, 4008, 3576, 3168, 2776, 2400, 2032, 1688, 1360, 1040, 728, 432, 136, -432, -136}
	g722IHN = [3]int{0, 1, 0}
	g722IHP = [3]int{0, 3, 2}
	g722WH  = [3]int{0, -214, 798}
	g722RH2 = [4]int{2, 1, 2, 1}
)

func sat16(v int) int { return min(max(v, -32768), 32767) }

func newG722Encoder() *g722Encoder {
	e := &g722Encoder{}
	e.low.det, e.high.det = 32, 8
	return e
}

func newG722Decoder() *g722Decoder {
	d := &g722Decoder{}
	d.low.det, d.high.det = 32, 8
	return d
}

func (b *g722Band) scale(step, limit, shift int) {
	b.nb = min(max((b.nb*127)>>7+step, 0), limit)
	mantissa, exponent := g722ILB[(b.nb>>6)&31], shift-(b.nb>>11)
	if exponent < 0 {
		mantissa <<= -exponent
	} else {
		mantissa >>= exponent
	}
	b.det = mantissa << 2
}

func (b *g722Band) predict(d int) {
	b.d[0] = d
	b.r[0] = sat16(b.s + d)
	b.p[0] = sat16(b.sz + d)
	sign := func(v int) int { return v >> 15 }
	// Second-order coefficient.
	w := sat16(b.a[1] << 2)
	if sign(b.p[0]) == sign(b.p[1]) {
		w = min(-w, 32767)
	}
	w >>= 7
	if sign(b.p[0]) == sign(b.p[2]) {
		w += 128
	} else {
		w -= 128
	}
	b.ap[2] = min(max(w+(b.a[2]*32512)>>15, -12288), 12288)
	// Primeira ordem.
	w = -192
	if sign(b.p[0]) == sign(b.p[1]) {
		w = 192
	}
	limit := sat16(15360 - b.ap[2])
	b.ap[1] = min(max(sat16(w+(b.a[1]*32640)>>15), -limit), limit)
	// Zeros.
	w = 128
	if d == 0 {
		w = 0
	}
	for i := 1; i < 7; i++ {
		step := -w
		if sign(b.d[i]) == sign(d) {
			step = w
		}
		b.bp[i] = sat16(step + (b.b[i]*32640)>>15)
	}
	for i := 6; i > 0; i-- {
		b.d[i], b.b[i] = b.d[i-1], b.bp[i]
	}
	for i := 2; i > 0; i-- {
		b.r[i], b.p[i], b.a[i] = b.r[i-1], b.p[i-1], b.ap[i]
	}
	b.sp = sat16((b.a[1]*sat16(2*b.r[1]))>>15 + (b.a[2]*sat16(2*b.r[2]))>>15)
	b.sz = 0
	for i := 6; i > 0; i-- {
		b.sz += (b.b[i] * sat16(2*b.d[i])) >> 15
	}
	b.sz = sat16(b.sz)
	b.s = sat16(b.sp + b.sz)
}

func (b *g722Band) lowStep(code int) {
	d := (b.det * g722QM4[code]) >> 15
	b.scale(g722WL[g722RL4[code]], 18432, 8)
	b.predict(d)
}

func (b *g722Band) highStep(code int) {
	d := (b.det * g722QM2[code]) >> 15
	b.scale(g722WH[g722RH2[code]], 22528, 10)
	b.predict(d)
}

// Encode takes an even number of 16 kHz samples.
func (e *g722Encoder) Encode(pcm []int16) []byte {
	out := make([]byte, 0, len(pcm)/2)
	for j := 0; j+1 < len(pcm); j += 2 {
		copy(e.x[:22], e.x[2:])
		e.x[22], e.x[23] = int(pcm[j]), int(pcm[j+1])
		odd, even := 0, 0
		for i, c := range g722QMF {
			odd += e.x[2*i] * c
			even += e.x[2*i+1] * g722QMF[11-i]
		}
		low, high := (even+odd)>>14, (even-odd)>>14

		diff := sat16(low - e.low.s)
		w := diff
		if diff < 0 {
			w = -(diff + 1)
		}
		i := 1
		for i < 30 && w >= (g722Q6[i]*e.low.det)>>12 {
			i++
		}
		codeLow := g722ILP[i]
		if diff < 0 {
			codeLow = g722ILN[i]
		}
		e.low.lowStep(codeLow >> 2)

		diff = sat16(high - e.high.s)
		w = diff
		if diff < 0 {
			w = -(diff + 1)
		}
		i = 1
		if w >= (564*e.high.det)>>12 {
			i = 2
		}
		codeHigh := g722IHP[i]
		if diff < 0 {
			codeHigh = g722IHN[i]
		}
		e.high.highStep(codeHigh)
		out = append(out, byte(codeHigh<<6|codeLow))
	}
	return out
}

// Decode returns two 16 kHz samples per byte.
func (d *g722Decoder) Decode(data []byte) []int16 {
	out := make([]int16, 0, len(data)*2)
	limit := func(v int) int { return min(max(v, -16384), 16383) }
	for _, v := range data {
		codeLow, codeHigh := int(v)&63, int(v)>>6
		low := limit(d.low.s + (d.low.det*g722QM6[codeLow])>>15)
		d.low.lowStep(codeLow >> 2)
		high := limit(d.high.s + (d.high.det*g722QM2[codeHigh])>>15)
		d.high.highStep(codeHigh)
		copy(d.x[:22], d.x[2:])
		d.x[22], d.x[23] = low+high, low-high
		first, second := 0, 0
		for i, c := range g722QMF {
			second += d.x[2*i] * c
			first += d.x[2*i+1] * g722QMF[11-i]
		}
		out = append(out, int16(sat16(first>>11)), int16(sat16(second>>11)))
	}
	return out
}
