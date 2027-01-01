// SPDX-License-Identifier: AGPL-3.0-only

package extension

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/boa-z/vowifi-go/runtimehost/voicehost"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
	engmedia "github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/media"
	"github.com/lovitus/mdd-sim-gateway/providers/vowifi-go/internal/service"
)

type loop struct {
	pcm  chan engmedia.PCMFrame
	errs chan error
	ends atomic.Int32
}

func (l *loop) WritePCM(b []byte, at time.Time) (bool, error) {
	select {
	case l.pcm <- engmedia.PCMFrame{Data: append([]byte(nil), b...), CapturedAt: at}:
	default:
	}
	return true, nil
}
func (l *loop) PCM() <-chan engmedia.PCMFrame { return l.pcm }
func (l *loop) Errors() <-chan error          { return l.errs }
func (l *loop) End(context.Context) (voicehost.DialogInfoResult, error) {
	l.ends.Add(1)
	return voicehost.DialogInfoResult{Accepted: true, StatusCode: 200}, nil
}

type inbox struct {
	line
	call    *loop
	calls   []string // callers, in order
	next    atomic.Int32
	answers atomic.Int32
}

func (i *inbox) Start(context.Context) (service.Runtime, error) { return i, nil }
func (i *inbox) Close(context.Context) error                    { return nil }
func (i *inbox) PendingIncomingCall() (vowifiipc.PendingIncomingCall, bool) {
	n := int(i.next.Load())
	if n >= len(i.calls) {
		return vowifiipc.PendingIncomingCall{}, false
	}
	return vowifiipc.PendingIncomingCall{CallID: "in-" + string(rune(48+n)), Caller: i.calls[n], Callee: "sip:me@ims", ReceivedAt: time.Now()}, true
}
func (i *inbox) AnswerIncomingCall(context.Context, string, int) (service.VoiceCall, error) {
	i.answers.Add(1)
	i.next.Add(1)
	return i.call, nil
}
func (i *inbox) RejectIncomingCall(string) error { return nil }
