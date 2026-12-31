package mail

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func draftsText(view connector.TextView) (string, error) {
	var items []draftSummary
	if err := json.Unmarshal(view.Data, &items); err != nil {
		return "", err
	}
	var listed draftListing
	if len(view.Meta) > 0 {
		if err := json.Unmarshal(view.Meta, &listed); err != nil {
			return "", err
		}
	}
	if len(items) == 0 && len(listed.Unreadable) == 0 {
		return view.Text("mail.drafts.empty", map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, item.ID+"  "+item.Updated.UTC().Format(time.RFC3339)+"  "+mailbox.JoinAddresses(item.To, item.Cc, item.Bcc)+"  "+item.Subject+"  "+strconv.Itoa(item.Attachments))
	}
	if len(listed.Unreadable) > 0 {
		lines = append(lines, view.Text("mail.drafts.unreadable", map[string]any{paramIDs: strings.Join(listed.Unreadable, ", ")}))
	}
	if listed.Truncated {
		lines = append(lines, view.Text(keyLsTruncated, map[string]any{textLimit: ListMessages}))
	}
	return strings.Join(lines, "\n"), nil
}

func draftText(view connector.TextView) (string, error) {
	var draft mailbox.Draft
	if err := json.Unmarshal(view.Data, &draft); err != nil {
		return "", err
	}
	head := []string{view.Text("mail.read.subject", map[string]any{textValue: draft.Subject})}
	fields := []struct {
		key   string
		value string
	}{
		{"mail.read.from", draft.From},
		{"mail.read.to", draft.To},
		{"mail.read.cc", draft.Cc},
		{"mail.read.bcc", draft.Bcc},
		{"mail.draft.reply", draft.ReplyTo},
	}
	for _, field := range fields {
		if field.value != "" {
			head = append(head, view.Text(field.key, map[string]any{textValue: field.value}))
		}
	}
	head = append(head, view.Text("mail.read.date", map[string]any{textValue: draft.Updated.UTC().Format(time.RFC3339)}))
	for _, item := range draft.Attachments {
		key := "mail.draft.attachment"
		if item.Link {
			key = "mail.draft.link"
		}
		head = append(head, view.Text(key, map[string]any{textName: item.Name, textSize: item.Size}))
	}
	return strings.Join(head, "\n") + "\n\n" + draft.Body, nil
}
