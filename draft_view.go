package mail

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
)

func draftsText(view contracts.TextView) (string, error) {
	var items []draftSummary
	if err := json.Unmarshal(view.Data, &items); err != nil {
		return "", err
	}
	if len(items) == 0 {
		return view.Text("mail.drafts.empty", map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(items))
	for _, item := range items {
		lines = append(lines, item.ID+"  "+item.Updated.UTC().Format(time.RFC3339)+"  "+item.To+"  "+item.Subject+"  "+strconv.Itoa(item.Attachments))
	}
	return strings.Join(lines, "\n"), nil
}

func draftText(view contracts.TextView) (string, error) {
	var draft Draft
	if err := json.Unmarshal(view.Data, &draft); err != nil {
		return "", err
	}
	head := []string{
		view.Text("mail.read.subject", map[string]any{textValue: draft.Subject}),
		view.Text("mail.read.to", map[string]any{textValue: draft.To}),
		view.Text("mail.read.date", map[string]any{textValue: draft.Updated.UTC().Format(time.RFC3339)}),
	}
	for _, item := range draft.Attachments {
		head = append(head, view.Text("mail.draft.attachment", map[string]any{"Name": item.Name, "Size": item.Size}))
	}
	return strings.Join(head, "\n") + "\n\n" + draft.Body, nil
}
