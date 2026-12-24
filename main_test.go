package mail

import (
	"testing"
	"time"
)

func TestTheRemotePassWaitsItsIntervalBetweenRuns(t *testing.T) {
	guard := newGuardTable(remoteInterval).of("mailbox")
	start := time.Now()
	if !guard.remoteDue(start) {
		t.Fatal("the first remote pass is not due")
	}
	if guard.remoteDue(start.Add(remoteInterval - time.Second)) {
		t.Fatal("a remote pass ran again before its interval")
	}
	if !guard.remoteDue(start.Add(remoteInterval)) {
		t.Fatal("the remote pass is not due after its interval")
	}
}
