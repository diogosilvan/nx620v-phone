package service

import (
	"testing"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

func TestCarrierCallIDFitsTheIPC(t *testing.T) {
	for _, carrier := range []string{"abc-1@10.1.2.3", "p65551t1234m5678c9s1@[2001:db8::1]", "x+y/z=%~(1)", "simples.1"} {
		id := publicCallID(carrier)
		if err := (vowifiipc.AnswerIncomingCallRequest{OperationID: "op-1", CallID: id, MediaBufferMS: 200}).Validate(); err != nil {
			t.Fatalf("%q: %v", carrier, err)
		}
		if id != publicCallID(carrier) || id == publicCallID(carrier+"0") {
			t.Fatal("the identifier must be stable and distinct")
		}
	}
	if publicCallID("simples.1") != "simples.1" {
		t.Fatal("a valid Call-ID must be kept")
	}
}
