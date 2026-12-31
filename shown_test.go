package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"
)

func TestHarmlessReplacesWhatDrivesATerminal(t *testing.T) {
	got := harmless("a\tb\r\nc\x1b]0;titre\x07d\u202ee\u009bf\re \u200f\U0001F469\u200d\U0001F4BB")
	want := "a\tb\nc\ufffd]0;titre\ufffdd\ufffde\ufffdf\ufffde \u200f\U0001F469\u200d\U0001F4BB"
	if got != want {
		t.Fatalf("harmless() = %q, want %q", got, want)
	}
}

func TestAHostileMessageOrFileSendsNoControlToTheTerminal(t *testing.T) {
	const hostile = "bonjour\x1b[2J\x07"
	fake := newFakeGmail()
	when := syncWhen()
	fake.addWithFiles("ca", "ana@shop.example", when.Add(-time.Hour), textFile("a.txt", "un\n"))
	fake.addWithFiles("cb", "ana@shop.example", when, textFile("a_v2.txt", hostile+"\n"))
	fake.add(gmailMessage("cc", "ana@shop.example", "Sujet", hostile, []string{"INBOX"}, when))
	instance, conn, config := builtMailbox(t, fake)
	if err := conn.Sync(context.Background(), config, tokenSecrets{token: fake.token}); err != nil {
		t.Fatal(err)
	}
	for operation, id := range map[string]string{operationCompare: "cb", operationRead: "cc"} {
		output, err := instance.Run(context.Background(), operation, connector.OperationCall{Target: config.Instance, Values: map[string]string{paramID: id}})
		if err != nil {
			t.Fatalf("%s: %v", operation, err)
		}
		raw, err := json.Marshal(output.Data)
		if err != nil {
			t.Fatal(err)
		}
		text, err := conn.Text(operation, connector.TextView{Data: raw, Text: func(key string, _ map[string]any) string { return key }})
		if err != nil || !strings.Contains(text, "bonjour") || strings.ContainsAny(text, "\x1b\x07") {
			t.Errorf("%s: text = %q, %v, want the word without any control character", operation, text, err)
		}
	}
}

func TestEveryOperationPrintsItsTextWithoutControlCharacters(t *testing.T) {
	_, conn, _ := builtMailbox(t, newFakeGmail())
	view := connector.TextView{Data: json.RawMessage("null"), Text: func(string, map[string]any) string { return "\x1b" }}
	for _, operation := range conn.Operations() {
		text, err := conn.Text(operation.Name, view)
		if errors.Is(err, connector.ErrNoText) {
			continue
		}
		if err != nil || strings.Contains(text, "\x1b") {
			t.Errorf("%s: text = %q, %v, want no control character", operation.Name, text, err)
		}
	}
}
