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
	keyDayTooOld       = "mail.error.day_too_old"
	keyDaysEmpty       = "mail.days.empty"
	keyDayHead         = "mail.day.head"
	dayTextBytesPerKiB = 1 << 10
)

// ErrBadDay refuses a day that is not a real date written YYYY-MM-DD.
var ErrBadDay = &messageError{text: "a day is a real date written YYYY-MM-DD", key: keyBadDay}

// ErrBadDaySummary refuses a day summary whose text is empty or larger than 8 KiB.
var ErrBadDaySummary = &messageError{
	text:   fmt.Sprintf("a day summary holds text of at most %d KiB", mailbox.MaxDaySummaryBytes/dayTextBytesPerKiB),
	key:    keyBadDaySummary,
	params: map[string]any{"TextKiB": mailbox.MaxDaySummaryBytes / dayTextBytesPerKiB},
}

// ErrDayTooOld refuses a day older than every summary of a box that already keeps its 60 days.
var ErrDayTooOld = &messageError{
	text:   fmt.Sprintf("the box keeps %d day summaries, all more recent than this day", mailbox.MaxDaySummaries),
	key:    keyDayTooOld,
	params: map[string]any{"Days": mailbox.MaxDaySummaries},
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
		change, writeErr := box.writeDayNow(layout, folder, day, text, ids)
		written = change
		return writeErr
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: written}, nil
}

func (a *account) writeDayNow(layout placement, folder, day, text string, ids []string) (dayChange, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return dayChange{}, err
	}
	if memberErr := a.checkMembers(lib, layout, folder, ids); memberErr != nil {
		return dayChange{}, memberErr
	}
	covered := make([]mailbox.Message, 0, len(ids))
	for _, identifier := range ids {
		message, getErr := lib.Get(identifier)
		if getErr != nil {
			return dayChange{}, getErr
		}
		covered = append(covered, message)
	}
	summary, ok := mailbox.NewDaySummary(day, text, covered, a.clock())
	if !ok {
		return dayChange{}, ErrBadDaySummary
	}
	return dayChange{Day: day, Covered: len(summary.Covered)}, storeDay(lib, summary)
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
	held := set.Keep(func(summary mailbox.DaySummary) bool { return !summary.ExcludedBy(box.exclusions) }).Newest(mailbox.MaxDaySummaries)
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
	}, daysOp).WithText(shownText(daysText))
}

func dayOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		dayWriteOperation(),
		daysOperation(),
	}
}
