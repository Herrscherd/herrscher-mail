package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/docx"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
	"github.com/Herrscherd/herrscher-mail/internal/mimetext"
	"github.com/Herrscherd/herrscher-mail/internal/textdiff"
)

const (
	operationCompare   = "compare"
	paramPart          = "part"
	compareDiffBytes   = 64 << 10
	docxMediaType      = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	keyCompareNone     = "mail.compare.none"
	keyCompareCurrent  = "mail.compare.current"
	keyComparePrevious = "mail.compare.previous"
	keyCompareSame     = "mail.compare.identical"
	keyCompareDiffers  = "mail.compare.differs"
	keyCompareSameText = "mail.compare.same_text"
	keyCompareNotRead  = "mail.compare.not_read"
	keyCompareTooLong  = "mail.compare.too_long"
	keyCompareCut      = "mail.compare.diff_cut"
	textID             = "ID"
	textSize           = "Size"
	textDate           = "Date"
)

type compared struct {
	ID   string    `json:"id"`
	Date time.Time `json:"date"`
	Name string    `json:"name"`
	Size int64     `json:"size"`
}

type comparison struct {
	Current   compared  `json:"current"`
	Previous  *compared `json:"previous,omitempty"`
	Identical bool      `json:"identical"`
	Read      bool      `json:"read"`
	TooLong   bool      `json:"too_long,omitempty"`
	Diff      string    `json:"diff,omitempty"`
	DiffCut   bool      `json:"diff_cut,omitempty"`
}

func compareOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationCompare, Help: "mail.op.compare", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params: []connector.OperationParam{
			mailboxParam(),
			{Name: paramID, Help: helpParamID, Role: connector.ParamValue, Required: true},
			{Name: paramPart, Help: "mail.param.part", Role: connector.ParamValue},
		},
		MaxDataBytes: messageDataBytes,
	}, compare).WithText(shownText(compareText))
}

func compare(ctx context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	messageID, _ := call.Value(paramID)
	wanted, _ := call.Value(paramPart)
	current, err := box.message(messageID)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	target, err := chooseAttachment(current, wanted)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	view := comparison{Current: versionOf(current, target)}
	previous, found := mailbox.FindPrevious(current, mailbox.VersionKey(target.Name), box.visibleIn(lib))
	if !found {
		return connector.OperationOutput{Data: view}, nil
	}
	now, err := box.provider.attachmentContent(ctx, lib, current, target)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	before, err := box.provider.attachmentContent(ctx, lib, previous.Message, previous.Attachment)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	earlier := versionOf(previous.Message, previous.Attachment)
	earlier.Size = int64(len(before.Data))
	view.Previous = &earlier
	view.Current.Size = int64(len(now.Data))
	view.Identical = bytes.Equal(now.Data, before.Data)
	if view.Identical {
		return connector.OperationOutput{Data: view}, nil
	}
	before.Type = readableType(before.Type, earlier.Name)
	now.Type = readableType(now.Type, view.Current.Name)
	return connector.OperationOutput{Data: withDiff(view, before, now)}, nil
}

func withDiff(view comparison, before, now attachmentBytes) comparison {
	oldText, oldRead := readContent(before)
	newText, newRead := readContent(now)
	view.Read = oldRead && newRead
	if !view.Read {
		return view
	}
	diff, err := textdiff.Between(oldText, newText, compareDiffBytes)
	if errors.Is(err, textdiff.ErrTooLong) {
		view.TooLong = true
		return view
	}
	view.Diff, view.DiffCut = diff.Text, diff.Cut
	return view
}

func readContent(content attachmentBytes) (string, bool) {
	switch {
	case content.Type == docxMediaType:
		text, err := docx.Text(content.Data)
		return text, err == nil
	case isTextMedia(content.Type):
		return mimetext.DecodeCharset(content.Charset, content.Data), true
	}
	return "", false
}

func readableType(declared, name string) string {
	if declared == docxMediaType || isTextMedia(declared) {
		return declared
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".docx":
		return docxMediaType
	case ".txt", ".csv", ".md", ".json", ".xml":
		return "text/plain"
	}
	return declared
}

func isTextMedia(mediaType string) bool {
	return strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || mediaType == "application/xml"
}

func versionOf(message mailbox.Message, attachment mailbox.Attachment) compared {
	return compared{ID: message.ID, Date: message.Date, Name: attachment.Name, Size: attachment.Size}
}

func chooseAttachment(message mailbox.Message, wanted string) (mailbox.Attachment, error) {
	switch {
	case len(message.Attachments) == 0:
		return mailbox.Attachment{}, ErrNoAttachmentCompare
	case wanted == "" && len(message.Attachments) == 1:
		return message.Attachments[0], nil
	case wanted == "":
		return mailbox.Attachment{}, ErrPartNeeded
	}
	if matched := attachmentsWhere(message, func(item mailbox.Attachment) bool { return item.Part == wanted }); len(matched) == 1 {
		return matched[0], nil
	}
	matched := attachmentsWhere(message, func(item mailbox.Attachment) bool { return strings.EqualFold(item.Name, wanted) })
	switch len(matched) {
	case 0:
		return mailbox.Attachment{}, ErrNoAttachmentCompare
	case 1:
		return matched[0], nil
	}
	return mailbox.Attachment{}, ErrPartNeeded
}

func attachmentsWhere(message mailbox.Message, keep func(mailbox.Attachment) bool) []mailbox.Attachment {
	var matched []mailbox.Attachment
	for _, item := range message.Attachments {
		if keep(item) {
			matched = append(matched, item)
		}
	}
	return matched
}

func compareText(view connector.TextView) (string, error) {
	var found comparison
	if err := json.Unmarshal(view.Data, &found); err != nil {
		return "", err
	}
	lines := []string{view.Text(keyCompareCurrent, versionParams(found.Current))}
	if found.Previous == nil {
		return view.Text(keyCompareNone, map[string]any{textName: found.Current.Name}), nil
	}
	lines = append(lines, view.Text(keyComparePrevious, versionParams(*found.Previous)))
	switch {
	case found.Identical:
		lines = append(lines, view.Text(keyCompareSame, nil))
	case !found.Read:
		lines = append(lines, view.Text(keyCompareNotRead, nil))
	case found.TooLong:
		lines = append(lines, view.Text(keyCompareTooLong, nil))
	case found.Diff == "" && !found.DiffCut:
		lines = append(lines, view.Text(keyCompareSameText, nil))
	default:
		lines = append(lines, view.Text(keyCompareDiffers, nil))
		if found.Diff != "" {
			lines = append(lines, found.Diff)
		}
		if found.DiffCut {
			lines = append(lines, view.Text(keyCompareCut, nil))
		}
	}
	return strings.Join(lines, "\n"), nil
}

func versionParams(item compared) map[string]any {
	return map[string]any{
		textID: item.ID, textDate: item.Date.UTC().Format(time.RFC3339), textName: item.Name, textSize: item.Size,
	}
}
