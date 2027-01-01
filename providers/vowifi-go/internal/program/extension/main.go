// SPDX-License-Identifier: AGPL-3.0-only

// mdd-sip is a SIP extension: it connects a softphone, IP phone or PBX on the local network
// to a running mdd-vowifi provider.
package extension

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

// Main runs mdd-sip with the arguments of the process.
func Main() {
	log.SetFlags(log.LstdFlags | log.LUTC)
	if len(os.Args) != 2 {
		log.Fatal("usage: mdd-sip CONFIG.json")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := newServer(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("extension ready at %s:%d", s.ip, s.laddr.Port)
	s.watch()
	s.close()
	if cfg.Register {
		off, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := s.engine.Stop(off, vowifiipc.LifecycleRequest{OperationID: s.op("stop")})
		log.Printf("line stopped, failed=%t", err != nil)
	}
}
