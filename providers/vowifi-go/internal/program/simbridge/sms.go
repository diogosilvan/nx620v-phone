// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"bufio"
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	maxSMS      = 500      // the oldest leave when the file reaches twice this
	maxSMSEvent = 64 << 10 // the provider limits the text to 16 KB
)

// smsEvent holds the provider fields that matter for a received message or a delivery report.
type smsEvent struct {
	EventID    string    `json:"event_id"`
	Kind       string    `json:"kind"`
	ObservedAt time.Time `json:"observed_at"`
	Sender     string    `json:"sender"`
	Body       string    `json:"body"`
	MessageID  string    `json:"message_id"`
	State      string    `json:"state"`
	RPCause    int       `json:"rp_cause"`
}

type smsRecord struct {
	ID   string    `json:"id"`
	At   time.Time `json:"at"`
	From string    `json:"from"`
	Text string    `json:"text"`
	// Only in the delivery reports.
	Message string `json:"message,omitempty"`
	State   string `json:"state,omitempty"`
	Cause   int    `json:"cause,omitempty"`
}

// inbox takes the SMS that arrived over VoWiFi. The provider drops its own copy only after the
// 204, so the message is synced to disk before the reply.
type inbox struct {
	path, token string
	mu          sync.Mutex
	list        []smsRecord
	reports     *inbox // what the carrier said later about the messages sent
}

func openInbox(path, token string) (*inbox, error) {
	b, err := openRecords(path, token)
	if err != nil {
		return nil, err
	}
	b.reports, err = openRecords(filepath.Join(filepath.Dir(path), "delivery.jsonl"), token)
	return b, err
}

func openRecords(path, token string) (*inbox, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	b := &inbox{path: path, token: token}
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	partial := len(raw) > 0 && raw[len(raw)-1] != '\n'
	s := bufio.NewScanner(bytes.NewReader(raw))
	s.Buffer(nil, 2*maxSMSEvent)
	for s.Scan() {
		var m smsRecord
		if json.Unmarshal(s.Bytes(), &m) != nil || m.ID == "" { // power loss in the middle of a line
			partial = true
			continue
		}
		b.list = append(b.list, m)
	}
	if err := s.Err(); err != nil {
		return nil, err // never overwrite what could not be read
	}
	if partial {
		return b, b.rewrite(b.list)
	}
	return b, nil
}

func (b *inbox) has(id string) bool {
	for _, m := range b.list {
		if m.ID == id {
			return true
		}
	}
	return false
}

func (b *inbox) add(m smsRecord) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.has(m.ID) { // the carrier repeats a message it saw no confirmation for
		return nil
	}
	if len(b.list) >= 2*maxSMS {
		list := append(append([]smsRecord(nil), b.list[len(b.list)-maxSMS+1:]...), m)
		if err := b.rewrite(list); err != nil {
			return err
		}
		b.list = list
		return nil
	}
	line, _ := json.Marshal(m)
	f, err := os.OpenFile(b.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil {
		_, err = f.Write(append(line, '\n'))
		if err == nil {
			err = f.Sync()
		}
		if err != nil { // disk full: leave no half line behind
			_ = f.Truncate(st.Size())
		}
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		b.list = append(b.list, m)
	}
	return err
}

func (b *inbox) rewrite(list []smsRecord) error {
	var buf bytes.Buffer
	for _, m := range list {
		line, _ := json.Marshal(m)
		buf.Write(append(line, '\n'))
	}
	tmp := b.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(buf.Bytes()); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, b.path)
}

func (b *inbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+b.token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "PUT /v1/media/providers", "DELETE /v1/media/providers", "PUT /v1/provider/facts":
		// The provider enables messaging only if this registration answers. Nothing in it is stored.
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxSMSEvent))
		w.WriteHeader(http.StatusNoContent)
		return
	case "POST /v1/provider/messages":
	default:
		http.NotFound(w, r)
		return
	}
	var e smsEvent
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSMSEvent)).Decode(&e) != nil || e.EventID == "" {
		http.Error(w, "invalid", http.StatusBadRequest)
		return
	}
	if e.Kind == "received" {
		if err := b.add(smsRecord{ID: e.EventID, At: e.ObservedAt, From: sender(e.Sender), Text: e.Body}); err != nil {
			log.Print("could not store an SMS; the provider will try again")
			http.Error(w, "storage", http.StatusInternalServerError)
			return
		}
		log.Print("SMS stored")
	}
	if e.Kind == "delivery" && e.MessageID != "" {
		if err := b.reports.add(smsRecord{ID: e.EventID, At: e.ObservedAt, Message: e.MessageID, State: e.State, Cause: e.RPCause}); err != nil {
			log.Print("could not store a delivery report; the provider will try again")
			http.Error(w, "storage", http.StatusInternalServerError)
			return
		}
		switch e.State {
		case "delivered":
			log.Print("SMS delivered")
		case "failed":
			log.Printf("SMS not delivered: status 0x%02x", e.RPCause)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// sender strips the SIP address around the number or name.
func sender(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"sip:", "sips:", "tel:"} {
		if rest, ok := strings.CutPrefix(s, p); ok {
			s, _, _ = strings.Cut(rest, "@")
			s, _, _ = strings.Cut(s, ";")
		}
	}
	return s
}
