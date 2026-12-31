package swu

import (
	"context"
	"testing"
	"time"
)

type lossyTransport struct {
	ikeCloseTransport
	lose, sent int
	first      []byte
}

func (l *lossyTransport) ExchangeIKE(ctx context.Context, request []byte) ([]byte, error) {
	l.sent++
	if l.first == nil {
		l.first = request
	} else if string(l.first) != string(request) {
		l.t.Error("a retransmission must be the same packet")
	}
	if l.sent <= l.lose {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return l.ikeCloseTransport.ExchangeIKE(ctx, request)
}

func TestTeardownSurvivesALostDelete(t *testing.T) {
	init, child := ikeControlInit(t), packetChildSA(true)
	tr := &lossyTransport{lose: 1, ikeCloseTransport: ikeCloseTransport{t: t, init: init, keys: init.Keys, child: child, messageID: 8}}
	control := &ikePacketTunnelControl{init: init, keys: init.Keys, child: child, nextMessageID: 8, transport: tr}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := control.close(ctx); err != nil {
		t.Fatalf("one lost DELETE failed the teardown: %v", err)
	}
	if tr.sent != 2 || !tr.sawIKEDelete || !tr.sawChildDelete {
		t.Fatalf("sent=%d ike=%t child=%t", tr.sent, tr.sawIKEDelete, tr.sawChildDelete)
	}
}
