package mailbox

import (
	"strings"
	"testing"
)

func TestAFieldBeyondItsBoundIsCutAndMarkedTruncated(t *testing.T) {
	message := Message{Subject: strings.Repeat("s", MaxFieldBytes+1)}.Bounded()
	if len(message.Subject) != MaxFieldBytes || !message.Truncated {
		t.Fatalf("subject = %d bytes, truncated = %v, want %d bytes marked truncated", len(message.Subject), message.Truncated, MaxFieldBytes)
	}
}

func TestAMessageWhoseDomainListIsCutIsExcludedByAnyExclusion(t *testing.T) {
	excluded, err := ParseExclusions("bank.example")
	if err != nil {
		t.Fatal(err)
	}
	cut := Message{DomainsCut: true}
	if !excluded.ExcludesMessage(cut) {
		t.Error("a message whose domain list is cut is not excluded by an existing exclusion")
	}
	if (Exclusions{}).ExcludesMessage(cut) {
		t.Error("a message is excluded although no domain is")
	}
}
