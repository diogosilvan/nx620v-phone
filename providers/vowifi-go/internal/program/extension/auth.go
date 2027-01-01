// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	realm     = "mdd-sip"
	nonceLife = 2 * time.Minute
	maxWrong  = 8
	banTime   = 10 * time.Minute
)

type guard struct {
	user, password string
	key            [32]byte
	mu             sync.Mutex
	wrong          map[netip.Addr]*failures
	used           map[string]uint64 // nonce -> highest nc accepted
	last           atomic.Int64      // nonces never repeat, even with a coarse clock
}

type failures struct {
	n     int
	until time.Time
}

func newGuard(user, password string) *guard {
	g := &guard{user: user, password: password, wrong: map[netip.Addr]*failures{}, used: map[string]uint64{}}
	_, _ = rand.Read(g.key[:])
	return g
}

func (g *guard) stamp() int64 {
	for {
		last := g.last.Load()
		if next := max(time.Now().UnixNano(), last+1); g.last.CompareAndSwap(last, next) {
			return next
		}
	}
}

func (g *guard) nonce(now time.Time) string {
	stamp := strconv.FormatInt(now.UnixNano(), 16)
	mac := hmac.New(sha256.New, g.key[:])
	mac.Write([]byte(stamp))
	return stamp + "-" + hex.EncodeToString(mac.Sum(nil)[:12])
}

func (g *guard) fresh(nonce string, now time.Time) bool {
	stamp, _, _ := strings.Cut(nonce, "-")
	n, err := strconv.ParseInt(stamp, 16, 64)
	if err != nil {
		return false
	}
	at := time.Unix(0, n)
	return subtle.ConstantTimeCompare([]byte(g.nonce(at)), []byte(nonce)) == 1 && now.Sub(at) < nonceLife && now.Sub(at) > -time.Second
}

func (g *guard) challenge(stale bool) string {
	c := fmt.Sprintf(`Digest realm="%s", nonce="%s", algorithm=MD5, qop="auth"`, realm, g.nonce(time.Unix(0, g.stamp())))
	if stale {
		c += ", stale=true"
	}
	return c
}

func (g *guard) banned(ip netip.Addr) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	f := g.wrong[ip]
	return f != nil && f.n >= maxWrong && time.Now().Before(f.until)
}

func digestFields(header string) map[string]string {
	out := map[string]string{}
	rest := strings.TrimSpace(header)
	if len(rest) < 7 || !strings.EqualFold(rest[:7], "digest ") {
		return out
	}
	rest = rest[7:]
	for rest != "" {
		name, after, ok := strings.Cut(rest, "=")
		if !ok {
			break
		}
		name = strings.ToLower(strings.Trim(name, " ,\t"))
		after = strings.TrimSpace(after)
		var value string
		if strings.HasPrefix(after, `"`) {
			value, rest, _ = strings.Cut(after[1:], `"`)
		} else {
			value, rest, _ = strings.Cut(after, ",")
			value = strings.TrimSpace(value)
		}
		out[name] = value
	}
	return out
}

func md5hex(s string) string {
	sum := md5.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

// check returns ok, or stale when the password is right but the nonce expired or was already used.
func (g *guard) check(header, method string, ip netip.Addr) (ok, stale bool) {
	if header == "" {
		return false, false
	}
	f := digestFields(header)
	ha1 := md5hex(g.user + ":" + realm + ":" + g.password)
	want := md5hex(strings.Join([]string{ha1, f["nonce"], f["nc"], f["cnonce"], "auth", md5hex(method + ":" + f["uri"])}, ":"))
	right := f["qop"] == "auth" && f["realm"] == realm && subtle.ConstantTimeCompare([]byte(f["username"]), []byte(g.user)) == 1 &&
		subtle.ConstantTimeCompare([]byte(strings.ToLower(f["response"])), []byte(want)) == 1
	now := time.Now()
	g.mu.Lock()
	defer g.mu.Unlock()
	if !right {
		w := g.wrong[ip]
		if w == nil || now.After(w.until) {
			if len(g.wrong) > 256 {
				clear(g.wrong)
			}
			w = &failures{}
			g.wrong[ip] = w
		}
		w.n++
		w.until = now.Add(banTime)
		return false, false
	}
	if !g.fresh(f["nonce"], now) {
		return false, true
	}
	count, err := strconv.ParseUint(f["nc"], 16, 64)
	if err != nil || count <= g.used[f["nonce"]] {
		return false, true
	}
	for nonce := range g.used {
		if !g.fresh(nonce, now) {
			delete(g.used, nonce)
		}
	}
	g.used[f["nonce"]] = count
	delete(g.wrong, ip)
	return true, false
}
