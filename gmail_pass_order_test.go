package mail

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestAPassKeepsTheOrderOfItsSteps(t *testing.T) {
	fake, _, _, config := writeMailboxAt(t, syncWhen)
	setDate(t, config, "0a1", syncWhen().Add(time.Hour))
	setDate(t, config, "0d4", syncWhen().Add(-time.Minute))
	fake.add(gmailMessage("0e5", "Shop <a@shop.example>", "Nouveau", "Arrivage", []string{mailbox.InboxLabel}, ruleFuture()))
	lib, err := openLibrary(instanceRoot(config))
	if err != nil {
		t.Fatal(err)
	}
	rule := mailbox.Rule{Name: "shop", Created: ruleFuture().Add(-time.Hour), Conditions: map[string]string{paramQuery: "Nouveau"}, Actions: []string{"star"}}
	if err = lib.SaveRules([]mailbox.Rule{rule}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	client := newRemote(server.URL+"/users/me", server.Client(), fake.token, time.Millisecond)
	syncer, err := newGmailSync(lib, mailbox.Exclusions{}, client, newGuardTable(0).of(lib.Root()), syncWhen)
	if err != nil {
		t.Fatal(err)
	}
	syncer.state.Listing = true
	syncer.state.Verify = true
	syncer.state.VerifyAfter = "0a1"
	mark := fake.requestCount()
	if err = syncer.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/history", "/messages/0e5", "/messages/0e5",
		"/messages/batchModify",
		"/messages",
		"/messages/0d4", "/messages/0e5",
		"/messages/0a1",
		"/messages/batchModify",
	}
	if got := mailRequestsSince(fake, mark); !slices.Equal(got, want) {
		t.Errorf("the pass asked Gmail for\n%v\nwant history, rules, listing, verification, doubtful snoozes, then due ones\n%v", got, want)
	}
	if got := fake.labelsOf("0e5"); !slices.Contains(got, mailbox.StarredLabel) {
		t.Errorf("remote labels of 0e5 = %v, want the rule applied", got)
	}
	if got := fake.labelsOf("0d4"); !slices.Contains(got, mailbox.InboxLabel) {
		t.Errorf("remote labels of 0d4 = %v, want the due message back in the inbox", got)
	}
}

func mailRequestsSince(f *fakeGmail, mark int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var requests []string
	for _, path := range f.paths[mark:] {
		path = strings.TrimPrefix(path, "/users/me")
		if path == "/history" || strings.HasPrefix(path, "/messages") {
			requests = append(requests, path)
		}
	}
	return requests
}
