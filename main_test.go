package mail

import (
	"os"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	remoteEvery = 0
	os.Exit(m.Run())
}

func TestTheRemotePassWaitsItsIntervalBetweenRuns(t *testing.T) {
	previous := remoteEvery
	remoteEvery = remoteInterval
	t.Cleanup(func() { remoteEvery = previous })
	guard := &mailboxGuard{}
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
