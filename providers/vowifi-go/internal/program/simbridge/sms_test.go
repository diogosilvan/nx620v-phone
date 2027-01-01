// SPDX-License-Identifier: AGPL-3.0-only

package simbridge

import (
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func post(b *inbox, token, method, path, body string) int {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	return w.Code
}

const msg = `{"event_id":"%s","kind":"received","observed_at":"2026-01-02T03:04:05Z","sender":"sip:+5534900000000@ims.test;user=phone","body":"hi\nçã"}`

func TestInbox(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x", "sms.jsonl")
	b, err := openInbox(p, "t")
	if err != nil {
		t.Fatal(err)
	}
	send := func(id string) int { return post(b, "t", "POST", "/v1/provider/messages", fmt.Sprintf(msg, id)) }
	if post(b, "wrong", "POST", "/v1/provider/messages", fmt.Sprintf(msg, "z")) != 401 {
		t.Error("accepted without the token")
	}
	for _, x := range []string{"PUT /v1/media/providers", "DELETE /v1/media/providers", "PUT /v1/provider/facts"} {
		m, u, _ := strings.Cut(x, " ")
		if c := post(b, "t", m, u, "{}"); c != 204 {
			t.Error(x, c)
		}
	}
	if send("a") != 204 || send("a") != 204 || send("b") != 204 || post(b, "t", "POST", "/v1/provider/messages", "{") != 400 {
		t.Fatal("wrong status code")
	}
	if b, err = openInbox(p, "t"); err != nil || len(b.list) != 2 || b.list[0].From != "+5534900000000" || b.list[0].Text != "hi\nçã" {
		t.Fatalf("%v %+v", err, b.list)
	}
	if send("a") != 204 || len(b.list) != 2 {
		t.Error("duplicated after a restart")
	}
	// power loss while writing
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"id":"c","te`)
	f.Close()
	if b, err = openInbox(p, "t"); err != nil || len(b.list) != 2 || send("c") != 204 {
		t.Fatal(err, len(b.list))
	}
	if b, err = openInbox(p, "t"); err != nil || len(b.list) != 3 {
		t.Fatal(err, len(b.list))
	}
}

func TestInboxFailsLoudly(t *testing.T) {
	b, err := openInbox(filepath.Join(t.TempDir(), "sms"), "t")
	if err != nil {
		t.Fatal(err)
	}
	os.Mkdir(b.path, 0o700) // makes writing fail
	if c := post(b, "t", "POST", "/v1/provider/messages", fmt.Sprintf(msg, "a")); c != 500 || len(b.list) != 0 {
		t.Fatal("confirmed an SMS that was not stored:", c)
	}
}

func TestInboxTrims(t *testing.T) {
	b, _ := openInbox(filepath.Join(t.TempDir(), "sms"), "t")
	for i := range 2*maxSMS + 1 {
		b.list = append(b.list, smsRecord{ID: fmt.Sprint(i)})
	}
	if err := b.add(smsRecord{ID: "new"}); err != nil {
		t.Fatal(err)
	}
	c, err := openInbox(b.path, "t")
	if err != nil || len(c.list) != maxSMS || c.list[maxSMS-1].ID != "new" {
		t.Fatal(err, len(c.list))
	}
}

func TestDeliveryReports(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sms.jsonl")
	b, err := openInbox(p, "t")
	if err != nil {
		t.Fatal(err)
	}
	const report = `{"event_id":"e%d","kind":"delivery","observed_at":"2026-01-02T03:04:05Z","message_id":"m-%d","state":"%s","rp_cause":%d}`
	for i, x := range []struct {
		state string
		cause int
	}{{"delivered", 0}, {"failed", 68}, {"failed", 68}} {
		if c := post(b, "t", "POST", "/v1/provider/messages", fmt.Sprintf(report, min(i, 1), min(i, 1), x.state, x.cause)); c != 204 {
			t.Fatal(c)
		}
	}
	if b, err = openInbox(p, "t"); err != nil || len(b.list) != 0 || len(b.reports.list) != 2 {
		t.Fatal("a report must not look like a received SMS, nor repeat", err)
	}
	if r := b.reports.list[1]; r.Message != "m-1" || r.State != "failed" || r.Cause != 68 {
		t.Fatalf("%+v", r)
	}
	os.Remove(b.reports.path)
	os.Mkdir(b.reports.path, 0o700) // makes writing fail
	if c := post(b, "t", "POST", "/v1/provider/messages", fmt.Sprintf(report, 9, 9, "failed", 68)); c != 500 {
		t.Fatal("confirmed a report that was not stored:", c)
	}
}
