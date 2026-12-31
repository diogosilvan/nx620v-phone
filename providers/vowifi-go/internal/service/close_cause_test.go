package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/boa-z/vowifi-go/runtimehost/voiceclient"
	"github.com/lovitus/mdd-sim-gateway/go-runtime/vowifiipc"
)

func TestStopNamesTheStepThatFailed(t *testing.T) {
	refused := fmt.Errorf("%w: deregister 403 Forbidden", voiceclient.ErrRegistrationRejected)
	for _, c := range []struct {
		sip, tunnel error
		want        string
	}{
		{refused, nil, "deregister_failed"},
		{context.DeadlineExceeded, context.DeadlineExceeded, "deregister_failed"},
		{nil, context.DeadlineExceeded, "tunnel_close_unconfirmed"},
	} {
		backend, err := NewBackend("line-1", "native", "process-1", &fakeFactory{run: &fakeRuntime{closeErr: classifyUpstreamClose(c.sip, nil, c.tunnel, true)}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := backend.Start(t.Context(), vowifiipc.LifecycleRequest{OperationID: "a"}); err != nil {
			t.Fatal(err)
		}
		r, err := backend.Stop(t.Context(), vowifiipc.LifecycleRequest{OperationID: "b"})
		if err != nil || r.Code != "stopped_with_warning" || r.Status.Runtime.Code != c.want {
			t.Errorf("got %s/%s %v, want %s", r.Code, r.Status.Runtime.Code, err, c.want)
		}
	}
}

func TestCloseCauseHidesIdentities(t *testing.T) {
	for want, err := range map[string]error{
		"ok": nil, "sip_403": fmt.Errorf("%w: deregister 403 x", voiceclient.ErrRegistrationRejected),
		"no_answer": context.DeadlineExceeded, "transport_error": errors.New("dial 2001:db8::1 001010123456789"),
	} {
		if got := closeCause(err); got != want || strings.Contains(got, "2001") {
			t.Errorf("closeCause(%v)=%q, want %q", err, got, want)
		}
	}
}
