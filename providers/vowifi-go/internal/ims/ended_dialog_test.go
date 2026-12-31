package ims

import (
	"testing"

	"github.com/boa-z/vowifi-go/runtimehost/voicehost"
)

// 481 without an error means the dialog is already gone. The call must end instead of being kept for another BYE.
func TestIncomingCallEndsWhenItsDialogIsAlreadyGone(t *testing.T) {
	terminator := &incomingTerminator{result: voicehost.DialogInfoResult{StatusCode: 481, Reason: "Call/Transaction Does Not Exist"}}
	released := 0
	call := &InboundMediaCall{callID: "gone", terminator: terminator, onEnded: func(*InboundMediaCall) { released++ }}
	for range 2 {
		if result, err := call.End(t.Context()); err != nil || !result.Accepted || result.StatusCode != 481 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	}
	if terminator.count() != 1 || released != 1 {
		t.Fatalf("BYE sent %d times, call released %d times", terminator.count(), released)
	}
}
