package mail

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const keyOutboxTruncated = "mail.outbox.truncated"

func outboxText(view connector.TextView) (string, error) {
	var listing mailbox.OutgoingListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyOutboxEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for _, entry := range listing.Entries {
		lines = append(lines, outboxLine(view, entry))
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyOutboxTruncated, map[string]any{textShown: len(listing.Entries), textTotal: listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func outboxLine(view connector.TextView, entry mailbox.OutgoingEntry) string {
	line := entry.ID + "  " + view.Text(outboxStateKey(entry.State), nil)
	if !entry.Departs.IsZero() {
		line += "  " + entry.Departs.UTC().Format(time.RFC3339)
	}
	if entry.Recipients != "" {
		line += "  " + entry.Recipients
	}
	if entry.Subject != "" {
		line += "  " + entry.Subject
	}
	return line
}

func outboxStateKey(state mailbox.OutgoingState) string {
	return "mail.outbox.state." + string(state)
}
