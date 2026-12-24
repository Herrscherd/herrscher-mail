package mail

import (
	"encoding/json"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func outboxText(view contracts.TextView) (string, error) {
	var listing outboxListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyOutboxEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		lines = append(lines, outboxLine(entry))
	}
	return strings.Join(lines, "\n"), nil
}

func outboxLine(entry outboxEntry) string {
	line := entry.ID + "  " + entry.State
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
