package swuruntime

import "testing"

func TestParseDNSIgnoresUnspecified(t *testing.T) {
	if got, err := ParseDNS([]string{"::", "0.0.0.0"}); err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
	if got, err := ParseDNS([]string{"::", "192.0.2.53"}); err != nil || len(got) != 1 || got[0].String() != "192.0.2.53" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := ParseDNS([]string{"lixo"}); err == nil {
		t.Fatal("invalid address accepted")
	}
}
