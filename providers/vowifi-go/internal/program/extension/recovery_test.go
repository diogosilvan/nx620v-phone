// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
)

// fallingLine loses its tunnel while the engine still reports it as running.
type fallingLine struct {
	inbox
	starts atomic.Int32
	dead   atomic.Bool
}

func (l *fallingLine) Start(context.Context) (service.Runtime, error) {
	l.starts.Add(1)
	l.dead.Store(false)
	return l, nil
}

func (l *fallingLine) Layers() service.Layers {
	if !l.dead.Load() {
		return l.line.Layers()
	}
	down := vowifiipc.LayerStatus{Condition: vowifiipc.LayerDegraded, Code: "userspace_stack_failed"}
	blocked := vowifiipc.LayerStatus{Condition: vowifiipc.LayerBlocked, Code: "userspace_stack_failed"}
	return service.Layers{Tunnel: down, IMS: blocked, Voice: blocked, Messaging: blocked}
}

func TestLineComesBackAfterTunnelLoss(t *testing.T) {
	t.Parallel()
	l := &fallingLine{}
	url, token := lineEngine(t, l)
	startRamal(t, url, token)
	if l.starts.Load() != 1 {
		t.Fatalf("starts=%d", l.starts.Load())
	}
	l.dead.Store(true)
	time.Sleep(4 * time.Second)
	if l.starts.Load() != 1 {
		t.Fatal("restarted within a minute of the previous start: the carrier would see a registration storm")
	}
	for deadline := time.Now().Add(70 * time.Second); l.starts.Load() < 2 && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
	if l.starts.Load() != 2 {
		t.Fatal("the line never came back")
	}
}

// stuckLine cannot be closed at the first attempt.
type stuckLine struct {
	fallingLine
	closes atomic.Int32
}

func (l *stuckLine) Start(context.Context) (service.Runtime, error) {
	l.starts.Add(1)
	l.dead.Store(false)
	return l, nil
}

func (l *stuckLine) Close(context.Context) error {
	if l.closes.Add(1) == 1 {
		return context.DeadlineExceeded
	}
	return nil
}

func TestLineComesBackAfterFailedStop(t *testing.T) {
	t.Parallel()
	l := &stuckLine{}
	url, token := lineEngine(t, l)
	startRamal(t, url, token)
	l.dead.Store(true)
	for deadline := time.Now().Add(80 * time.Second); l.starts.Load() < 2 && time.Now().Before(deadline); {
		time.Sleep(200 * time.Millisecond)
	}
	if l.starts.Load() != 2 || l.closes.Load() != 2 {
		t.Fatalf("starts=%d closes=%d", l.starts.Load(), l.closes.Load())
	}
}
