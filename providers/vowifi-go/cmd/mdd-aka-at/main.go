// SPDX-License-Identifier: AGPL-3.0-only

// mdd-aka-at connects mdd-vowifi to a SIM that is reachable only through AT commands, such as
// the one inside a 5G router. It takes the place of MDD Core and MDD Agent on that device.
//
// The provider receives a challenge (RAND and AUTN) from the carrier and asks for the answer over
// HTTP, on loopback only. This program opens a separate channel on the SIM, authenticates once and
// returns the answer as it came. It accepts no other command and never logs challenges or keys.
//
// With -sms it also stores the SMS that the provider receives (see sms.go).
package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	usimAID      = "A0000000871002"
	atTimeout    = 5 * time.Second
	totalTimeout = 14 * time.Second // the provider waits 15 s
	maxPerMinute = 6                // a looping provider must not hammer the SIM
)

// atFunc sends one AT command and returns the modem's text.
type atFunc func(ctx context.Context, cmd string) (string, error)

// atCommand runs the vendor's AT program without a shell: nothing in a request becomes a system command.
func atCommand(argv []string) atFunc {
	return func(ctx context.Context, cmd string) (string, error) {
		c := exec.CommandContext(ctx, argv[0], append(argv[1:len(argv):len(argv)], cmd)...)
		c.WaitDelay = time.Second
		out, err := c.Output()
		if ctx.Err() != nil {
			return "", errors.New("modem timeout")
		}
		var ee *exec.ExitError
		if err != nil && !errors.As(err, &ee) {
			return "", errors.New("cannot run the AT program")
		}
		return string(out), nil
	}
}

type failure struct {
	Kind       string `json:"kind"`
	Code       string `json:"code"`
	Retryable  bool   `json:"retryable"`
	RetryAfter int64  `json:"retry_after_ms,omitempty"`
}

func (f *failure) Error() string { return f.Code }

type challenge struct {
	OperationID string `json:"operation_id"`
	CardID      string `json:"card_id"`
	Application string `json:"application"`
	RAND        []byte `json:"rand"`
	AUTN        []byte `json:"autn"`
}

type answer struct {
	OperationID       string   `json:"operation_id"`
	SessionGeneration string   `json:"session_generation"`
	Body              []byte   `json:"body,omitempty"`
	SW1               byte     `json:"sw1,omitempty"`
	SW2               byte     `json:"sw2,omitempty"`
	Failure           *failure `json:"failure,omitempty"`
}

type bridge struct {
	at      atFunc
	token   string
	card    string // expected ICCID: another active profile must not answer for this line
	session string
	now     func() time.Time

	mu   sync.Mutex
	last []time.Time
}

var (
	reCRSM = regexp.MustCompile(`\+CRSM:\s*144\s*,\s*0\s*,\s*"?([0-9A-Fa-f]{20})`)
	reCCHO = regexp.MustCompile(`(?m)(?:\+CCHO:\s*|^\s*)([1-9]\d?)\s*$`)
	reCGLA = regexp.MustCompile(`\+CGLA:\s*(\d+)\s*,\s*"?([0-9A-Fa-f]+)`)
	reID   = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
)

func (b *bridge) send(ctx context.Context, cmd string) (string, error) {
	c, cancel := context.WithTimeout(ctx, atTimeout)
	defer cancel()
	return b.at(c, cmd)
}

// iccid reads the identifier of the active profile (EF_ICCID, digits swapped in pairs).
func (b *bridge) iccid(ctx context.Context) (string, error) {
	raw, err := b.send(ctx, "AT+CRSM=176,12258,0,0,10")
	if err != nil {
		return "", err
	}
	m := reCRSM.FindStringSubmatch(raw)
	if m == nil {
		return "", errors.New("the SIM did not report its ICCID")
	}
	s := []byte(strings.ToUpper(m[1]))
	for i := 0; i < len(s); i += 2 {
		s[i], s[i+1] = s[i+1], s[i]
	}
	return strings.TrimRight(string(s), "F"), nil
}

func (b *bridge) allow() bool {
	t := b.now()
	keep := b.last[:0]
	for _, x := range b.last {
		if t.Sub(x) < time.Minute {
			keep = append(keep, x)
		}
	}
	b.last = keep
	if len(keep) >= maxPerMinute {
		return false
	}
	b.last = append(b.last, t)
	return true
}

// authenticate runs one authentication. Repeating it on its own could desynchronize the SIM.
func (b *bridge) authenticate(ctx context.Context, q challenge) (body []byte, sw1, sw2 byte, f *failure) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ctx.Err() != nil { // the provider gave up while waiting for its turn
		return nil, 0, 0, &failure{Kind: "transport", Code: "canceled", Retryable: true}
	}
	if q.CardID != b.card {
		return nil, 0, 0, &failure{Kind: "conflict", Code: "card_mismatch"}
	}
	if q.Application != "usim" {
		return nil, 0, 0, &failure{Kind: "rejected", Code: "application_unavailable"}
	}
	if !b.allow() {
		return nil, 0, 0, &failure{Kind: "not_ready", Code: "rate_limited", Retryable: true, RetryAfter: 60000}
	}
	id, err := b.iccid(ctx)
	if err != nil {
		log.Print("ICCID: ", err)
		return nil, 0, 0, &failure{Kind: "not_ready", Code: "card_unreadable", Retryable: true}
	}
	if id != b.card {
		log.Print("the active profile does not belong to this line")
		return nil, 0, 0, &failure{Kind: "conflict", Code: "card_mismatch"}
	}
	raw, err := b.send(ctx, `AT+CCHO="`+usimAID+`"`)
	m := reCCHO.FindStringSubmatch(strings.ReplaceAll(raw, "\r", ""))
	if err != nil || m == nil {
		return nil, 0, 0, &failure{Kind: "not_ready", Code: "channel_unavailable", Retryable: true}
	}
	ch, _ := strconv.Atoi(m[1])
	defer func() { // close even if the provider gave up, or the SIM runs out of channels
		for range 2 {
			c, cancel := context.WithTimeout(context.Background(), atTimeout)
			r, e := b.at(c, fmt.Sprintf("AT+CCHC=%d", ch))
			cancel()
			if e == nil && strings.Contains(r, "OK") {
				return
			}
		}
		log.Printf("SIM channel %d may still be open", ch)
	}()
	if ch > 3 { // the class byte is coded differently above this
		return nil, 0, 0, &failure{Kind: "failed", Code: "channel_unsupported"}
	}
	apdu := fmt.Sprintf("%02X8800812210%X10%X00", ch, q.RAND, q.AUTN)
	for range 4 {
		raw, err := b.send(ctx, fmt.Sprintf(`AT+CGLA=%d,%d,"%s"`, ch, len(apdu), apdu))
		if err != nil {
			return nil, 0, 0, &failure{Kind: "transport", Code: "modem_timeout"}
		}
		g := reCGLA.FindStringSubmatch(raw)
		if g == nil {
			return nil, 0, 0, &failure{Kind: "transport", Code: "invalid_card_response"}
		}
		r, err := hex.DecodeString(g[2])
		if err != nil || len(r) < 2 {
			return nil, 0, 0, &failure{Kind: "transport", Code: "invalid_card_response"}
		}
		body, sw1, sw2 = append(body, r[:len(r)-2]...), r[len(r)-2], r[len(r)-1]
		if sw1 != 0x61 {
			return body, sw1, sw2, nil
		}
		apdu = fmt.Sprintf("%02XC00000%02X", ch, sw2) // the SIM kept the answer: fetch it
	}
	return nil, 0, 0, &failure{Kind: "transport", Code: "invalid_card_response"}
}

func (b *bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	reply := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	deny := func(code int, why string) {
		reply(code, map[string]any{"failure": failure{Kind: "rejected", Code: why}})
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.token)) != 1 {
		deny(http.StatusUnauthorized, "unauthorized")
		return
	}
	if r.URL.Path != "/v1/agent/aka" || r.Method != http.MethodPost {
		deny(http.StatusNotFound, "not_found")
		return
	}
	var in struct {
		AKA challenge `json:"aka"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil || d.Decode(&struct{}{}) != io.EOF || !reID.MatchString(in.AKA.OperationID) ||
		len(in.AKA.RAND) != 16 || len(in.AKA.AUTN) != 16 {
		deny(http.StatusBadRequest, "invalid_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), totalTimeout)
	defer cancel()
	body, s1, s2, f := b.authenticate(ctx, in.AKA)
	out := answer{OperationID: in.AKA.OperationID, SessionGeneration: b.session, Failure: f}
	if f != nil {
		log.Print("challenge not answered: ", f.Code)
	} else {
		out.Body, out.SW1, out.SW2 = body, s1, s2
		log.Print("challenge: ", outcome(body, s1, s2))
	}
	reply(http.StatusOK, out)
}

// outcome describes the result without revealing keys.
func outcome(body []byte, s1, s2 byte) string {
	switch {
	case s1 == 0x90 && len(body) > 0 && body[0] == 0xDB:
		return "answered by the SIM"
	case s1 == 0x90 && len(body) > 0 && body[0] == 0xDC:
		return "the SIM asked for resynchronization"
	case s1 == 0x98 && s2 == 0x62:
		return "refused by the SIM: the carrier's signature is wrong"
	}
	return fmt.Sprintf("the SIM returned %02X%02X", s1, s2)
}

// settings come from the provider's own file, so that the two can never disagree.
type settings struct {
	Agent struct {
		URL   string `json:"broker_url"`
		Token string `json:"broker_token"`
		Card  string `json:"card_id"`
	} `json:"agent"`
	Core struct {
		URL   string `json:"registration_url"`
		Token string `json:"registration_token"`
	} `json:"core"`
}

func load(path string) (s settings, addr string, err error) {
	st, err := os.Stat(path)
	if err != nil {
		return s, "", err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return s, "", errors.New("the configuration holds tokens: use chmod 600")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return s, "", err
	}
	if err = json.Unmarshal(raw, &s); err != nil {
		return s, "", errors.New("invalid configuration")
	}
	u, err := url.Parse(s.Agent.URL)
	if err != nil || u.Scheme != "http" || u.Path != "/v1/agent/aka" || u.Port() == "" {
		return s, "", errors.New("agent.broker_url must be http://127.0.0.1:PORT/v1/agent/aka")
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return s, "", errors.New("agent.broker_url must be a loopback address")
	}
	if len(s.Agent.Token) < 32 || !regexp.MustCompile(`^\d{18,20}$`).MatchString(s.Agent.Card) {
		return s, "", errors.New("agent.broker_token (32 characters or more) and agent.card_id (ICCID) are required")
	}
	if s.Core.URL != "" && (s.Core.URL != "http://"+u.Host+"/v1/media/providers" || len(s.Core.Token) < 32) {
		return s, "", errors.New("core.registration_url must be http://" + u.Host + "/v1/media/providers, with a registration_token of 32 characters or more")
	}
	return s, u.Host, nil
}

func run() error {
	path := flag.String("config", "", "configuration file of the provider (0600)")
	modem := flag.String("at", "/usr/sbin/mobile_cli send_at_cmd", "program and arguments that send the AT command given as last argument")
	sms := flag.String("sms", "", "file that stores received SMS")
	flag.Parse()
	argv := strings.Fields(*modem)
	if len(argv) == 0 {
		return errors.New("-at must name a program")
	}
	s, addr, err := load(*path)
	if err != nil {
		return err
	}
	if (s.Core.URL != "") != (*sms != "") { // with only one of them the provider would lose messages silently
		return errors.New("to receive SMS, use -sms together with core.registration_url")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	b := &bridge{at: atCommand(argv), token: s.Agent.Token, card: s.Agent.Card, session: "at-" + rand.Text(), now: time.Now}
	mux := http.NewServeMux()
	mux.Handle("/", b)
	if *sms != "" {
		box, err := openInbox(*sms, s.Core.Token)
		if err != nil {
			l.Close()
			return err
		}
		mux.Handle("/v1/media/", box)
		mux.Handle("/v1/provider/", box)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 40 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- srv.Serve(l) }()
	log.Print("ready at ", l.Addr())
	select {
	case err := <-done:
		return err
	case <-ctx.Done(): // let a challenge in progress close its SIM channel
		c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		return srv.Shutdown(c)
	}
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
