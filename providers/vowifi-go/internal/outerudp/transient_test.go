// SPDX-License-Identifier: AGPL-3.0-only

package outerudp

import (
	"context"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"
)

// flakyConn fails like a UDP socket while the internet connection is briefly down.
type flakyConn struct {
	net.Conn
	mu            sync.Mutex
	reads, writes []error
	sent          int
	packets       chan []byte
}

func next(list *[]error) error {
	if len(*list) == 0 {
		return nil
	}
	err := (*list)[0]
	*list = (*list)[1:]
	return err
}

func (c *flakyConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	err := next(&c.reads)
	c.mu.Unlock()
	if err != nil {
		return 0, err
	}
	packet, ok := <-c.packets
	if !ok {
		return 0, net.ErrClosed
	}
	return copy(p, packet), nil
}

func (c *flakyConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := next(&c.writes); err != nil {
		return 0, err
	}
	c.sent++
	return len(p), nil
}

func (c *flakyConn) Close() error                     { return nil }
func (c *flakyConn) SetWriteDeadline(time.Time) error { return nil }

func flaky(t *testing.T, conn *flakyConn, established bool) *Transport {
	t.Helper()
	conn.packets = make(chan []byte, 1)
	transport, err := New(Config{DialContext: func(context.Context, string, string, time.Duration) (net.Conn, error) { return conn, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if err = transport.Bind("192.0.2.1:4500", time.Second); err != nil {
		t.Fatal(err)
	}
	if established {
		transport.selected = "192.0.2.1:4500"
	}
	return transport
}

func netError(err error) error { return &net.OpError{Op: "udp", Err: os.NewSyscallError("udp", err)} }

func TestShortOutageKeepsAnEstablishedTunnel(t *testing.T) {
	conn := &flakyConn{reads: []error{netError(syscall.ECONNREFUSED), netError(syscall.EHOSTUNREACH)}, writes: []error{netError(syscall.ENETUNREACH)}}
	transport := flaky(t, conn, true)
	esp := []byte{1, 2, 3, 4, 0, 0, 0, 1, 9}
	for range 2 {
		if err := transport.SendESPPacket(t.Context(), esp); err != nil {
			t.Fatalf("a lost packet was reported as a tunnel failure: %v", err)
		}
	}
	conn.packets <- esp
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if packet, err := transport.ReadESPPacket(ctx); err != nil || len(packet) != len(esp) || conn.sent != 1 {
		t.Fatalf("packet=%x sent=%d err=%v", packet, conn.sent, err)
	}
}

func TestUnreachableEndpointStillFailsFastBeforeTheTunnel(t *testing.T) {
	transport := flaky(t, &flakyConn{reads: []error{netError(syscall.ECONNREFUSED)}}, false)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if _, err := transport.ReadESPPacket(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("err=%v", err)
	}
}
