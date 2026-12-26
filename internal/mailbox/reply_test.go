package mailbox

import (
	"errors"
	"testing"
)

const (
	operatorAddress = "me@example.test"
	senderAddress   = "alice@example.test"
	copyAddress     = "bob@example.test"
)

func TestAReplyNeverAddressesTheOperator(t *testing.T) {
	message := Message{From: operatorAddress, To: senderAddress, Subject: "hello"}
	got := ReplyTarget(message, []string{operatorAddress})
	if got != "<"+senderAddress+">" {
		t.Fatalf("a reply to a message the operator sent = %q, want the sender", got)
	}
}

func TestAReplyToTheOperatorsOwnMessageTargetsItsRecipients(t *testing.T) {
	message := Message{From: operatorAddress, To: senderAddress + ", " + copyAddress}
	got := ReplyTarget(message, []string{operatorAddress})
	if got != "<"+senderAddress+">, <"+copyAddress+">" {
		t.Fatalf("target = %q, want the recipients of the message", got)
	}
}

func TestACopyDropsTheOperatorAndTheAddressedRecipient(t *testing.T) {
	message := Message{From: senderAddress, To: operatorAddress + ", " + senderAddress + ", " + copyAddress, Cc: "carol@example.test"}
	got, err := ReplyCopies(message, senderAddress, []string{operatorAddress})
	if err != nil {
		t.Fatal(err)
	}
	if got != "<"+copyAddress+">, <carol@example.test>" {
		t.Fatalf("copies = %q, want the other recipients without the operator and the addressed sender", got)
	}
}

func TestACopyListThatDoesNotParseIsRefused(t *testing.T) {
	message := Message{From: senderAddress, To: "not an address <<<"}
	_, err := ReplyCopies(message, senderAddress, nil)
	var refusal *RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != ReasonCopyUnparsable {
		t.Fatalf("copies of an unparsable list = %v, want ReasonCopyUnparsable", err)
	}
}

func TestASubjectGetsASingleReplyPrefix(t *testing.T) {
	cases := map[string]string{
		"hello":       "Re: hello",
		"Re: hello":   "Re: hello",
		"  RE: hello": "  RE: hello",
	}
	for subject, want := range cases {
		if got := ReplySubject(subject); got != want {
			t.Errorf("ReplySubject(%q) = %q, want %q", subject, got, want)
		}
	}
}

func TestTheReferenceChainEndsWithTheMessage(t *testing.T) {
	message := Message{MessageID: "<m2@example.test>", References: "<m0@example.test> <m1@example.test>"}
	if got := InReplyTo(message); got != "<m2@example.test>" {
		t.Errorf("InReplyTo = %q", got)
	}
	want := "<m0@example.test> <m1@example.test> <m2@example.test>"
	if got := ReplyReferences(message); got != want {
		t.Errorf("ReplyReferences = %q, want %q", got, want)
	}
}

func TestAMalformedMessageIDIsNotCitedAsReply(t *testing.T) {
	message := Message{MessageID: "m2@example.test"}
	if got := InReplyTo(message); got != "" {
		t.Errorf("InReplyTo of a bare identifier = %q, want empty", got)
	}
}

func TestJoinAddressesSkipsEmptyParts(t *testing.T) {
	if got := JoinAddresses(" ", senderAddress, "", copyAddress); got != senderAddress+", "+copyAddress {
		t.Errorf("JoinAddresses = %q", got)
	}
}

func TestACopyNeverRepeatsTheAddressedRecipient(t *testing.T) {
	message := Message{From: senderAddress, To: operatorAddress, Cc: copyAddress + ", carol@example.test"}
	got, err := ReplyCopies(message, copyAddress, []string{operatorAddress})
	if err != nil {
		t.Fatal(err)
	}
	if got != "<carol@example.test>" {
		t.Fatalf("copies = %q, want only the copy that is not addressed", got)
	}
}
