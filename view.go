package mail

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type summary struct {
	ID      string    `json:"id"`
	Thread  string    `json:"thread"`
	From    string    `json:"from"`
	Subject string    `json:"subject"`
	Date    time.Time `json:"date"`
	Labels  []string  `json:"labels"`
	Unread  bool      `json:"unread"`
	States  []string  `json:"states"`
	Snippet string    `json:"snippet"`

	SnoozedUntil *time.Time `json:"snoozed_until,omitempty"`
}

type fullMessage struct {
	summary

	To              string               `json:"to"`
	Cc              string               `json:"cc"`
	Body            string               `json:"body"`
	Truncated       bool                 `json:"truncated"`
	Attachments     []mailbox.Attachment `json:"attachments"`
	Links           []linkView           `json:"links,omitempty"`
	LinksUnreadable bool                 `json:"links_unreadable,omitempty"`
}

type listing struct {
	Truncated bool `json:"truncated"`
}

const (
	textValue      = "Value"
	textMailbox    = "Mailbox"
	textShown      = "Shown"
	textTotal      = "Total"
	helpParamID    = "mail.param.id"
	textLimit      = "Limit"
	textName       = "Name"
	keyLsTruncated = "mail.ls.truncated"
)

func summarize(message mailbox.Message, layout placement) summary {
	return summary{
		ID:           message.ID,
		Thread:       message.Thread,
		From:         message.From,
		Subject:      message.Subject,
		Date:         message.Date,
		Labels:       namesOf(message, layout.Names),
		Unread:       message.Unread,
		States:       layout.States(message),
		Snippet:      message.Snippet,
		SnoozedUntil: snoozedUntil(message, layout),
	}
}

func snoozedUntil(message mailbox.Message, layout placement) *time.Time {
	until, waiting := layout.Snoozed[message.ID]
	if !waiting {
		return nil
	}
	return &until
}

func full(message mailbox.Message, layout placement) fullMessage {
	return fullMessage{
		summary:     summarize(message, layout),
		To:          message.To,
		Cc:          message.Cc,
		Body:        message.Body,
		Truncated:   message.Truncated,
		Attachments: message.Attachments,
	}
}

func namesOf(message mailbox.Message, names map[string]string) []string {
	labels := make([]string, 0, len(message.LabelIDs))
	for _, labelID := range message.LabelIDs {
		if name, known := names[labelID]; known {
			labels = append(labels, name)
			continue
		}
		labels = append(labels, labelID)
	}
	return labels
}

func listText(view connector.TextView) (string, error) {
	var items []summary
	if err := json.Unmarshal(view.Data, &items); err != nil {
		return "", err
	}
	var cut listing
	if len(view.Meta) > 0 {
		if err := json.Unmarshal(view.Meta, &cut); err != nil {
			return "", err
		}
	}
	if len(items) == 0 {
		return view.Text("mail.ls.empty", map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(items)+1)
	for index := range items {
		lines = append(lines, summaryLine(&items[index]))
	}
	if cut.Truncated {
		lines = append(lines, view.Text(keyLsTruncated, map[string]any{textLimit: ListMessages}))
	}
	return strings.Join(lines, "\n"), nil
}

func summaryLine(item *summary) string {
	marker := " "
	if item.Unread {
		marker = "*"
	}
	line := marker + " " + item.ID + "  " + item.Date.UTC().Format(time.RFC3339) + "  " + item.From + "  " + item.Subject
	if len(item.States) > 0 {
		line += "  [" + strings.Join(item.States, ",") + "]"
	}
	return line
}

func foldersText(view connector.TextView) (string, error) {
	var counts []mailbox.FolderCount
	if err := json.Unmarshal(view.Data, &counts); err != nil {
		return "", err
	}
	lines := make([]string, 0, len(counts))
	for _, count := range counts {
		lines = append(lines, count.Name+"  "+strconv.Itoa(count.Messages)+"  "+strconv.Itoa(count.Unread))
	}
	return strings.Join(lines, "\n"), nil
}

func readText(view connector.TextView) (string, error) {
	var message fullMessage
	if err := json.Unmarshal(view.Data, &message); err != nil {
		return "", err
	}
	return messageText(view, message), nil
}

func messageText(view connector.TextView, message fullMessage) string {
	head := []string{
		view.Text("mail.read.subject", map[string]any{textValue: message.Subject}),
		view.Text("mail.read.from", map[string]any{textValue: message.From}),
		view.Text("mail.read.to", map[string]any{textValue: message.To}),
		view.Text("mail.read.date", map[string]any{textValue: message.Date.UTC().Format(time.RFC3339)}),
	}
	for _, attachment := range message.Attachments {
		head = append(head, view.Text("mail.read.attachment", map[string]any{
			"Part": attachment.Part, textName: attachment.Name, "Type": attachment.Type, textSize: attachment.Size,
		}))
	}
	head = append(head, linkLines(view, message.Links)...)
	if message.LinksUnreadable {
		head = append(head, view.Text(keyLinksUnread, nil))
	}
	text := strings.Join(head, "\n") + "\n\n" + message.Body
	if message.Truncated {
		text += "\n\n" + view.Text("mail.read.truncated", nil)
	}
	return text
}

func labelsText(view connector.TextView) (string, error) {
	var found []mailbox.Label
	if err := json.Unmarshal(view.Data, &found); err != nil {
		return "", err
	}
	if len(found) == 0 {
		return view.Text("mail.labels.empty", map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(found))
	for _, item := range found {
		lines = append(lines, item.Name)
	}
	return strings.Join(lines, "\n"), nil
}

func listingOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationLs, Help: "mail.op.ls", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params: []connector.OperationParam{
				mailboxParam(),
				{Name: paramFolder, Help: "mail.param.list_folder", Role: connector.ParamValue},
				{Name: paramLabel, Help: "mail.param.label", Role: connector.ParamValue},
				{Name: paramGroup, Help: "mail.param.group", Role: connector.ParamValue},
			},
			MaxDataBytes: listDataBytes,
		}, list).WithText(shownText(listText)),
		searchOperation(),
	}
}

func readingOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationRead, Help: "mail.op.read", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam(), {Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true}},
			MaxDataBytes: messageDataBytes,
		}, read).WithText(shownText(readText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationLabels, Help: "mail.op.labels", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, labels).WithText(shownText(labelsText)),
		aliasOperation(),
		compareOperation(),
		connector.NewOperation(connector.OperationSpec{
			Name: operationFolders, Help: "mail.op.folders", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, folders).WithText(shownText(foldersText)),
	}
}
