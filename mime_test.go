package mail

import (
	"slices"
	"testing"
	"time"
)

func TestTheEnvelopeHoldsEachRecipientOnceAndNeverTheSender(t *testing.T) {
	draft := Draft{From: "me@example.test", To: "alice@partner.test", Cc: "alice@partner.test, bob@partner.test", Bcc: "carol@partner.test"}
	message, err := buildOutgoing(draft, nil, "<id@example.test>", time.Now(), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alice@partner.test", "bob@partner.test", "carol@partner.test"}
	if !slices.Equal(message.Envelope, want) {
		t.Fatalf("envelope = %v, want %v", message.Envelope, want)
	}
}
