package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	operationDayWrite  = "day-write"
	operationDays      = "days"
	paramDay           = "day"
	paramText          = "text"
	keyBadDay          = "mail.error.bad_day"
	keyBadDaySummary   = "mail.error.bad_day_summary"
	keyDaysEmpty       = "mail.days.empty"
	keyDayHead         = "mail.day.head"
	dayTextBytesPerKiB = 1 << 10
)

// ErrBadDay refuses a day that is not a real date written AAAA-MM-JJ.
var ErrBadDay = &messageError{text: "a day is a real date written AAAA-MM-JJ", key: keyBadDay}

// ErrBadDaySummary refuses a day summary whose text is empty or larger than 8 KiB.
var ErrBadDaySummary = &messageError{
	text:   fmt.Sprintf("a day summary holds text of at most %d KiB", mailbox.MaxDaySummaryBytes/dayTextBytesPerKiB),
	key:    keyBadDaySummary,
	params: map[string]any{"TextKiB": mailbox.MaxDaySummaryBytes / dayTextBytesPerKiB},
}

type dayChange struct {
	Day     string `json:"day"`
	Covered int    `json:"covered"`
}

type dayEntry struct {
	Day     string    `json:"day"`
	Text    string    `json:"text"`
	Covered int       `json:"covered"`
	Written time.Time `json:"written"`
}

type daysListing struct {
	Entries []dayEntry `json:"entries"`
}

func dayWriteOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	raw, _ := call.Value(paramDay)
	text, _ := call.Value(paramText)
	day, ok := mailbox.ParseDay(raw)
	if !ok {
		return connector.OperationOutput{}, ErrBadDay
	}
	ids, err := requestedIDs(call)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	folder := call.Path(paramFolder).String()
	layout, err := box.placement()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	if !layout.Known(folder) {
		return connector.OperationOutput{}, ErrUnknownFolder
	}
	var written dayChange
	err = box.guards.of(box.root).hold(func() error {
		lib, err := box.openLibrary()
		if err != nil {
			return err
		}
		if err := box.checkMembers(lib, layout, folder, ids); err != nil {
			return err
		}
		covered := make([]mailbox.Message, 0, len(ids))
		for _, identifier := range ids {
			message, err := lib.Get(identifier)
			if err != nil {
				return err
			}
			covered = append(covered, message)
		}
		summary, ok := mailbox.NewDaySummary(day, text, covered, box.clock())
		if !ok {
			return ErrBadDaySummary
		}
		written = dayChange{Day: day, Covered: len(summary.Covered)}
		return storeDay(lib, summary)
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: written}, nil
}

func daysOp(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	set, err := lib.Days()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	index := mailbox.VisibleIndex(box.visibleIn(lib))
	held := set.Keep(func(summary mailbox.DaySummary) bool { return summary.Holds(index) }).Newest(mailbox.MaxDaySummaries)
	listing := daysListing{Entries: []dayEntry{}}
	for _, summary := range held {
		listing.Entries = append(listing.Entries, dayEntry{Day: summary.Day, Text: summary.Text, Covered: len(summary.Covered), Written: summary.Written})
	}
	return connector.OperationOutput{Data: listing}, nil
}

func daysText(view connector.TextView) (string, error) {
	var listing daysListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyDaysEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	blocks := make([]string, 0, len(listing.Entries))
	for _, entry := range listing.Entries {
		head := view.Text(keyDayHead, map[string]any{"Day": entry.Day, "Written": entry.Written.UTC().Format(time.RFC3339), "Covered": entry.Covered})
		blocks = append(blocks, head+"\n"+entry.Text)
	}
	return strings.Join(blocks, "\n\n"), nil
}

func dayWriteOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationDayWrite, Help: "mail.op.day-write", Resource: resourceMailbox, Effect: contracts.EffectWrite, Proposable: true,
		Params: []connector.OperationParam{
			mailboxParam(), folderParam(),
			choiceParam(paramDay, "mail.param.day", true),
			choiceParam(paramText, "mail.param.day_text", true),
			idsParam(),
		},
		MaxDataBytes: messageDataBytes,
	}, dayWriteOp)
}

func daysOperation() connector.Operation[*account] {
	return connector.NewOperation(connector.OperationSpec{
		Name: operationDays, Help: "mail.op.days", Resource: resourceMailbox, Effect: contracts.EffectRead,
		Params:       []connector.OperationParam{mailboxParam()},
		MaxDataBytes: listDataBytes,
	}, daysOp).WithText(daysText)
}

func dayOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		dayWriteOperation(),
		daysOperation(),
	}
}
