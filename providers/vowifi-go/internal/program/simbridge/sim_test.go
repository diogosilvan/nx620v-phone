// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func unhex(s string) []byte { b, _ := hex.DecodeString(s); return b }

type vector struct{ mac, macS, res, ck, ik, ak, akS []byte }

// milenage computes the functions of 3GPP TS 35.206. Only the fake SIM needs them: on a real
// device the key never leaves the card.
func milenage(k, opc, rand, sqn, amf []byte) vector {
	c, err := aes.NewCipher(k)
	if err != nil {
		panic(err)
	}
	enc := func(in [16]byte) (o [16]byte) { c.Encrypt(o[:], in[:]); return }
	xor := func(a, b []byte) (o [16]byte) {
		for i := range o {
			o[i] = a[i] ^ b[i]
		}
		return
	}
	temp := enc(xor(rand, opc))
	f := func(rot int, k byte) [16]byte {
		x := xor(temp[:], opc)
		var y [16]byte
		for i := range y {
			y[i] = x[(i+rot)%16]
		}
		y[15] ^= k
		y = enc(y)
		return xor(y[:], opc)
	}
	var in [16]byte
	copy(in[0:], sqn)
	copy(in[6:], amf)
	copy(in[8:], in[:8])
	x := xor(in[:], opc)
	var y [16]byte
	for i := range y {
		y[i] = x[(i+8)%16] ^ temp[i]
	}
	y = enc(y)
	o1, o2, o3, o4, o5 := xor(y[:], opc), f(0, 1), f(4, 2), f(8, 4), f(12, 8)
	return vector{mac: o1[:8], macS: o1[8:], res: o2[8:], ck: o3[:], ik: o4[:], ak: o2[:6], akS: o5[:6]}
}

// Test set 1 of 3GPP TS 35.208.
var (
	testK   = unhex("465b5ce8b199b49faa5f0a2ee238a6bc")
	testOPc = unhex("cd63cb71954a9f4e48a5994e37a02baf")
)

func TestMilenagePublishedSet(t *testing.T) {
	v := milenage(testK, testOPc, unhex("23553cbe9637a89d218ae64dae47bf35"), unhex("ff9bb4d0b607"), unhex("b9b9"))
	for _, c := range []struct {
		name, want string
		got        []byte
	}{{"f1", "4a9ffac354dfafb3", v.mac}, {"f1*", "01cfaf9ec4e871e9", v.macS}, {"f2", "a54211d5e3ba50bf", v.res},
		{"f3", "b40ba9a3c58b2a05bbf0d987b21bf8cb", v.ck}, {"f4", "f769bcd751044604127672711c6d3441", v.ik},
		{"f5", "aa689c648370", v.ak}, {"f5*", "451e8beca43b", v.akS}} {
		if hex.EncodeToString(c.got) != c.want {
			t.Errorf("%s = %x, want %s", c.name, c.got, c.want)
		}
	}
}

// fakeSIM answers AT commands like a modem with a USIM in it. mode picks a defect.
type fakeSIM struct {
	mode       string
	open       bool
	sqn, saved []byte
	challenges int
}

func (m *fakeSIM) at(ctx context.Context, cmd string) (string, error) {
	const refused = "\r\n+CME ERROR: 100\r\n"
	switch {
	case strings.HasPrefix(cmd, "AT+CRSM=176,12258"):
		id := "98551100000000000010" // 89551100000000000001
		if m.mode == "other profile" {
			id = "98551100000000000020"
		}
		return fmt.Sprintf("\r\n+CRSM: 144,0,\"%s\"\r\n\r\nOK\r\n", id), nil
	case cmd == `AT+CCHO="A0000000871002"`:
		if m.open || m.mode == "no channel" {
			return refused, nil
		}
		m.open = true
		return "\r\n+CCHO: 1\r\n\r\nOK\r\n", nil
	case cmd == "AT+CCHC=1":
		m.open = false
		return "\r\n+CCHC\r\n\r\nOK\r\n", nil
	case strings.HasPrefix(cmd, "AT+CGLA=1,"):
		q := regexp.MustCompile(`^AT\+CGLA=1,(\d+),"([0-9A-F]+)"$`).FindStringSubmatch(cmd)
		if !m.open || q == nil || q[1] != fmt.Sprint(len(q[2])) {
			return refused, nil
		}
		m.challenges++
		if m.mode == "stuck" {
			<-ctx.Done()
			return "", errors.New("modem timeout")
		}
		out := m.card(unhex(q[2]))
		return fmt.Sprintf("\r\n+CGLA: %d,\"%X\"\r\n\r\nOK\r\n", 2*len(out), out), nil
	}
	return refused, nil
}

// card checks the signature and the sequence before it reveals RES, CK and IK.
func (m *fakeSIM) card(a []byte) []byte {
	if a[1] == 0xC0 {
		return append(m.saved, 0x90, 0)
	}
	if len(a) != 40 || !bytes.Equal(a[:6], unhex("018800812210")) || a[22] != 16 {
		return unhex("6700")
	}
	rnd, autn, sqn := a[6:22], a[23:39], make([]byte, 6)
	for i, x := range milenage(testK, testOPc, rnd, sqn, autn[6:8]).ak {
		sqn[i] = autn[i] ^ x
	}
	v := milenage(testK, testOPc, rnd, sqn, autn[6:8])
	if !bytes.Equal(v.mac, autn[8:]) {
		return unhex("9862")
	}
	if m.sqn != nil && bytes.Compare(sqn, m.sqn) <= 0 {
		s := milenage(testK, testOPc, rnd, m.sqn, []byte{0, 0})
		o := []byte{0xDC, 14}
		for i := range 6 {
			o = append(o, m.sqn[i]^s.akS[i])
		}
		return append(append(o, s.macS...), 0x90, 0)
	}
	m.sqn = sqn
	o := append([]byte{0xDB, 8}, v.res...)
	o = append(append(o, 16), v.ck...)
	o = append(append(o, 16), v.ik...)
	if m.mode == "in parts" {
		m.saved = o
		return []byte{0x61, byte(len(o))}
	}
	return append(o, 0x90, 0)
}
