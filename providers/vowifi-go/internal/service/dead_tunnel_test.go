// SPDX-License-Identifier: AGPL-3.0-only

package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/usernet"
)

// Once the tunnel is closed no confirmation can arrive. Holding the call would block recovery forever.
func TestCallEndsWithItsTunnel(t *testing.T) {
	dead := vowifiipc.LayerStatus{Condition: vowifiipc.LayerDegraded, Code: "tunnel_liveness_failed"}
	t.Run("closed", func(t *testing.T) { endWithoutTunnel(t, fmt.Errorf("send BYE: %w", usernet.ErrClosed), nil) })
	t.Run("declared dead", func(t *testing.T) {
		endWithoutTunnel(t, context.DeadlineExceeded, &Layers{Tunnel: dead, IMS: dead, Voice: dead, Messaging: dead})
	})
}

func endWithoutTunnel(t *testing.T, endErr error, later *Layers) {
	call := newFakeVoiceCall()
	call.endErr = endErr
	runtime := &fakeRuntime{call: call}
	session := newFakeMediaSession()
	backend, err := NewBackendWithMediaStore("line-1", "native", "process-1", &fakeFactory{run: runtime}, NewMemoryOperationStore(),
		fakeMediaDirectory{session: session}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, err = backend.Start(ctx, vowifiipc.LifecycleRequest{OperationID: "start"}); err != nil {
		t.Fatal(err)
	}
	if _, err = backend.StartCall(ctx, vowifiipc.StartCallRequest{OperationID: "call", CallID: "call-1", Callee: "+1000000", MediaBufferMS: 500}); err != nil {
		t.Fatal(err)
	}
	runtime.layers = later
	ended, err := backend.EndCall(ctx, vowifiipc.EndCallRequest{OperationID: "end", CallID: "call-1", ReasonCode: "user_hangup"})
	if err != nil || ended.Status.ActiveCall != nil || !session.ended.Load() {
		t.Fatalf("ended=%+v err=%v", ended, err)
	}
	runtime.layers = &Layers{Tunnel: vowifiipc.LayerStatus{Condition: vowifiipc.LayerDegraded, Code: "userspace_stack_failed"}}
	if _, err = backend.Stop(ctx, vowifiipc.LifecycleRequest{OperationID: "stop", RequireIdle: true}); err != nil {
		t.Fatalf("the line cannot be recovered: %v", err)
	}
}
