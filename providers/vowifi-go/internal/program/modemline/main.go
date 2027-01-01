// SPDX-License-Identifier: AGPL-3.0-only

// mdd-volte offers the calls of the router's own modem (VoLTE) to mdd-sip. It replaces mdd-vowifi
// and mdd-aka-at: never run both lines for the same SIM at the same time.
package modemline

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/browsermedia"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/volte"
)

type config struct {
	Listen string `json:"listen"` // loopback address and port, the "engine" of mdd-sip
	Token  string `json:"token"`
}

type directory struct{ *browsermedia.Registry }

func (d directory) Lookup(id string) (service.BrowserMediaSession, bool) { return d.Session(id) }

// Main runs mdd-volte with the arguments of the process.
func Main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) != 2 {
		log.Fatal("usage: mdd-volte CONFIG.json")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	var cfg config
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&cfg); err != nil {
		log.Fatal("invalid configuration: ", err)
	}
	if at, err := netip.ParseAddrPort(cfg.Listen); err != nil || !at.Addr().IsLoopback() {
		log.Fatal("invalid configuration: listen must be a loopback address")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err = serve(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

func serve(ctx context.Context, cfg config) error {
	prefix := strconv.FormatInt(time.Now().UnixMilli(), 36)
	media, err := browsermedia.NewRegistry(cfg.Token, 0)
	if err != nil {
		return err
	}
	modem, card := hardware()
	factory := &volte.Factory{Modem: modem, Card: card, Poll: time.Second, RegisterTimeout: 45 * time.Second, Prefix: prefix}
	backend, err := service.NewBackendWithMediaStore("volte", "modem", "volte-"+prefix, factory, service.NewMemoryOperationStore(), directory{media}, 10*time.Second)
	if err != nil {
		return err
	}
	api, err := vowifiipc.NewAPI(backend, cfg.Token, time.Minute)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/media/", media)
	mux.Handle("/", api)
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	log.Print("volte: ready")
	select {
	case err = <-failed:
	case <-ctx.Done():
	}
	off, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, stopped := backend.Stop(off, vowifiipc.LifecycleRequest{OperationID: "shutdown-" + prefix})
	media.CloseAll()
	_ = server.Close()
	return errors.Join(err, stopped)
}
