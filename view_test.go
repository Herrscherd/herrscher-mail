package mail

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func testView(t *testing.T, data, meta any) contracts.TextView {
	t.Helper()
	raw, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	view := contracts.TextView{
		Target: mustName(t), Data: raw,
		Text: func(key string, params map[string]any) string { return fmt.Sprintf("%s %v", key, params) },
	}
	if meta != nil {
		view.Meta, err = json.Marshal(meta)
		if err != nil {
			t.Fatal(err)
		}
	}
	return view
}

func TestAListingReadsOneLinePerMessageAndMarksTheUnread(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := listText(testView(t, []summary{
		{ID: "0a", From: "a@shop.example", Subject: "Colis", Date: when, Unread: true},
		{ID: "0b", From: "b@shop.example", Subject: "Facture", Date: when},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "* 0a  2026-01-02T03:04:05Z  a@shop.example  Colis\n  0b  2026-01-02T03:04:05Z  b@shop.example  Facture"
	if text != want {
		t.Fatalf("listing = %q, want %q", text, want)
	}
}

func TestAListingLineShowsTheStatesOfTheMessage(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := listText(testView(t, []summary{
		{ID: "0a", From: "a@shop.example", Subject: "Colis", Date: when, Unread: true, States: []string{stateUnread, stateInbox}},
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := "* 0a  2026-01-02T03:04:05Z  a@shop.example  Colis  [unread,inbox]"
	if text != want {
		t.Fatalf("listing = %q, want %q", text, want)
	}
}

func TestAnEmptyListingSaysSoAndACutListingSaysItWasCut(t *testing.T) {
	empty, err := listText(testView(t, []summary{}, nil))
	if err != nil || empty != "mail.ls.empty map[Mailbox:work]" {
		t.Fatalf("empty listing = %q, %v", empty, err)
	}
	cut, err := listText(testView(t, []summary{{ID: "0a"}}, listing{Truncated: true}))
	if err != nil || !strings.HasSuffix(cut, fmt.Sprintf("mail.ls.truncated map[Limit:%d]", ListMessages)) {
		t.Fatalf("cut listing = %q, %v", cut, err)
	}
}

func TestAMessageReadsItsHeadersThenItsBody(t *testing.T) {
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	text, err := readText(testView(t, fullMessage{
		summary: summary{Subject: "Colis", From: "a@shop.example", Date: when},
		To:      "me@example.test", Body: "Bonjour",
		Truncated: true,
	}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(text, "mail.read.subject map[Value:Colis]\nmail.read.from map[Value:a@shop.example]\nmail.read.to map[Value:me@example.test]\nmail.read.date map[Value:2026-01-02T03:04:05Z]\n\nBonjour") {
		t.Fatalf("message = %q", text)
	}
	if !strings.HasSuffix(text, "mail.read.truncated map[]") {
		t.Fatalf("a truncated message does not say so: %q", text)
	}
}

func TestTheLabelListingNamesEachLabelOrSaysThereIsNone(t *testing.T) {
	text, err := labelsText(testView(t, []mailbox.Label{{ID: "INBOX", Name: "INBOX"}, {ID: "Label_1", Name: "Projets"}}, nil))
	if err != nil || text != "INBOX\nProjets" {
		t.Fatalf("labels = %q, %v", text, err)
	}
	empty, err := labelsText(testView(t, []mailbox.Label{}, nil))
	if err != nil || empty != "mail.labels.empty map[Mailbox:work]" {
		t.Fatalf("empty labels = %q, %v", empty, err)
	}
}
