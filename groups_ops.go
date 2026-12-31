package mail

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	operationGroups      = "groups"
	operationGroup       = "group"
	operationWeek        = "week"
	operationGroupRemove = "group-remove"
	keyGroupTruncated    = "mail.group.truncated"
	keyWeekTruncated     = "mail.week.truncated"
	paramGroupName       = "name"
	keyBadGroupName      = "mail.error.bad_group_name"
	keyNoGroup           = "mail.error.no_group"
	keyGroupsEmpty       = "mail.groups.empty"
	keyGroupsLine        = "mail.groups.line"
	keyGroupHead         = "mail.group.head"
	keyMemberLine        = "mail.member.line"
	keyWeekHead          = "mail.week.head"
	keyWeekEmpty         = "mail.week.empty"
	textStart            = "Start"
	textEnd              = "End"
	maxWeekGroups        = 20
	maxWeekMessages      = 50
	weekSpan             = 7 * 24 * time.Hour
)

// ErrBadGroupName refuses a group name that is empty, too long, has an edge space or holds a control or invisible character.
var ErrBadGroupName = &messageError{text: "a group name is 1 to 64 bytes, with no edge space and no control or invisible character", key: keyBadGroupName}

// ErrNoGroup reports a group the box does not hold.
var ErrNoGroup = &messageError{text: "no such group in this mailbox", key: keyNoGroup}

type groupSummary struct {
	Name     string `json:"name"`
	Messages int    `json:"messages"`
	Unread   int    `json:"unread"`
}

type groupsListing struct {
	Groups []groupSummary `json:"groups"`
}

type memberEntry struct {
	ID      string    `json:"id"`
	From    string    `json:"from"`
	Subject string    `json:"subject"`
	Date    time.Time `json:"date"`
	Unread  bool      `json:"unread"`
}

type groupListing struct {
	Name      string        `json:"name"`
	Total     int           `json:"total"`
	Truncated bool          `json:"truncated"`
	Entries   []memberEntry `json:"entries"`
}

type weekGroup struct {
	Name     string        `json:"name"`
	Total    int           `json:"total"`
	Messages []memberEntry `json:"messages"`
}

type weekListing struct {
	Start     time.Time   `json:"start"`
	End       time.Time   `json:"end"`
	Total     int         `json:"total"`
	Truncated bool        `json:"truncated"`
	Groups    []weekGroup `json:"groups"`
}

func (a *account) heldMembers(lib *library) (mailbox.MemberSet, error) {
	set, err := lib.Members()
	if err != nil {
		return nil, err
	}
	return set.Keep(func(member mailbox.Member) bool { return !member.ExcludedBy(a.exclusions) }), nil
}

func memberEntryOf(member mailbox.Member, live map[string]mailbox.Message) memberEntry {
	unread := member.Unread
	if current, found := live[member.Message]; found {
		unread = current.Unread
	}
	return memberEntry{ID: member.Message, From: member.From, Subject: member.Subject, Date: member.Date, Unread: unread}
}

func groupsOp(_ context.Context, box *account, _ connector.OperationCall) (connector.OperationOutput, error) {
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	held, err := box.heldMembers(lib)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	live := mailbox.VisibleIndex(box.visibleIn(lib))
	summaries := make(map[string]*groupSummary)
	for index := range held {
		member := held[index]
		summary, found := summaries[member.Group]
		if !found {
			summary = &groupSummary{Name: member.Group}
			summaries[member.Group] = summary
		}
		summary.Messages++
		if memberEntryOf(member, live).Unread {
			summary.Unread++
		}
	}
	listing := groupsListing{Groups: []groupSummary{}}
	for _, name := range slices.Sorted(maps.Keys(summaries)) {
		listing.Groups = append(listing.Groups, *summaries[name])
	}
	return connector.OperationOutput{Data: listing}, nil
}

func groupOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	name, _ := call.Value(paramGroupName)
	if !mailbox.CleanName(name, mailbox.MaxGroupNameBytes) {
		return connector.OperationOutput{}, ErrBadGroupName
	}
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	held, err := box.heldMembers(lib)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	members := held.Keep(func(member mailbox.Member) bool { return member.Group == name })
	if len(members) == 0 {
		return connector.OperationOutput{}, ErrNoGroup
	}
	live := mailbox.VisibleIndex(box.visibleIn(lib))
	listing := groupListing{Name: name, Total: len(members), Entries: []memberEntry{}}
	newest := members.Newest()
	if len(newest) > ListMessages {
		listing.Truncated = true
		newest = newest[:ListMessages]
	}
	for index := range newest {
		listing.Entries = append(listing.Entries, memberEntryOf(newest[index], live))
	}
	return connector.OperationOutput{Data: listing}, nil
}

func weekOp(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	since, err := optionalDate(call, paramSince)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	start := box.clock().Add(-weekSpan)
	if since.Set {
		start = since.Value
	}
	end := start.Add(weekSpan)
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	held, err := box.heldMembers(lib)
	if err != nil {
		return connector.OperationOutput{}, err
	}
	inWeek := held.Keep(func(member mailbox.Member) bool {
		return !member.Date.Before(start) && member.Date.Before(end)
	})
	live := mailbox.VisibleIndex(box.visibleIn(lib))
	listing := weekListing{Start: start, End: end, Total: len(inWeek), Groups: []weekGroup{}}
	byGroup := make(map[string][]mailbox.Member)
	for index := range inWeek {
		byGroup[inWeek[index].Group] = append(byGroup[inWeek[index].Group], inWeek[index])
	}
	names := slices.Sorted(maps.Keys(byGroup))
	if len(names) > maxWeekGroups {
		names = names[:maxWeekGroups]
		listing.Truncated = true
	}
	for _, name := range names {
		members := mailbox.MemberSet(byGroup[name]).Newest()
		group := weekGroup{Name: name, Total: len(members), Messages: []memberEntry{}}
		for index := range members[:min(len(members), maxWeekMessages)] {
			group.Messages = append(group.Messages, memberEntryOf(members[index], live))
		}
		listing.Groups = append(listing.Groups, group)
	}
	return connector.OperationOutput{Data: listing}, nil
}

func groupRemove(_ context.Context, box *account, call connector.OperationCall) (connector.OperationOutput, error) {
	name, _ := call.Value(paramGroupName)
	lib, err := box.openLibrary()
	if err != nil {
		return connector.OperationOutput{}, err
	}
	err = box.guards.of(box.root).hold(func() error {
		set, readErr := box.heldMembers(lib)
		if readErr != nil {
			return readErr
		}
		kept := set.Keep(func(member mailbox.Member) bool { return member.Group != name })
		if len(kept) == len(set) {
			return ErrNoGroup
		}
		return lib.SaveMembers(kept)
	})
	if err != nil {
		return connector.OperationOutput{}, err
	}
	return connector.OperationOutput{Data: ruleRemoval{Removed: name}}, nil
}

func groupsText(view connector.TextView) (string, error) {
	var listing groupsListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Groups) == 0 {
		return view.Text(keyGroupsEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Groups))
	for _, group := range listing.Groups {
		lines = append(lines, view.Text(keyGroupsLine, map[string]any{textName: group.Name, "Messages": group.Messages, "Unread": group.Unread}))
	}
	return strings.Join(lines, "\n"), nil
}

func groupText(view connector.TextView) (string, error) {
	var listing groupListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	lines := []string{view.Text(keyGroupHead, map[string]any{textName: listing.Name, textTotal: listing.Total})}
	return strings.Join(append(lines, memberLines(view, listing.Entries, listing.Total)...), "\n"), nil
}

func weekText(view connector.TextView) (string, error) {
	var listing weekListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Groups) == 0 {
		return view.Text(keyWeekEmpty, map[string]any{textStart: dayOf(listing.Start), textEnd: dayOf(listing.End)}), nil
	}
	lines := []string{view.Text(keyWeekHead, map[string]any{textStart: dayOf(listing.Start), textEnd: dayOf(listing.End), textTotal: listing.Total})}
	for _, group := range listing.Groups {
		lines = append(lines, view.Text(keyGroupHead, map[string]any{textName: group.Name, textTotal: group.Total}))
		lines = append(lines, memberLines(view, group.Messages, group.Total)...)
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyWeekTruncated, map[string]any{textShown: len(listing.Groups)}))
	}
	return strings.Join(lines, "\n"), nil
}

func memberLines(view connector.TextView, entries []memberEntry, total int) []string {
	lines := make([]string, 0, len(entries)+1)
	for _, entry := range entries {
		lines = append(lines, view.Text(keyMemberLine, map[string]any{"Date": entry.Date.UTC().Format(time.RFC3339), "From": entry.From, "Subject": entry.Subject}))
	}
	if len(entries) < total {
		lines = append(lines, view.Text(keyGroupTruncated, map[string]any{textShown: len(entries), textTotal: total}))
	}
	return lines
}

func dayOf(instant time.Time) string {
	return instant.UTC().Format(time.DateOnly)
}

func groupOperations() []connector.Operation[*account] {
	return []connector.Operation[*account]{
		connector.NewOperation(connector.OperationSpec{
			Name: operationGroups, Help: "mail.op.groups", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam()},
			MaxDataBytes: listDataBytes,
		}, groupsOp).WithText(shownText(groupsText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationGroup, Help: "mail.op.group", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params: []connector.OperationParam{
				mailboxParam(),
				{Name: paramGroupName, Help: "mail.param.group_name", Role: connector.ParamValue, Required: true},
			},
			MaxDataBytes: listDataBytes,
		}, groupOp).WithText(shownText(groupText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationWeek, Help: "mail.op.week", Resource: resourceMailbox, Effect: contracts.EffectRead,
			Params:       []connector.OperationParam{mailboxParam(), choiceParam(paramSince, "mail.param.week_since", false)},
			MaxDataBytes: listDataBytes,
		}, weekOp).WithText(shownText(weekText)),
		connector.NewOperation(connector.OperationSpec{
			Name: operationGroupRemove, Help: "mail.op.group_remove", Resource: resourceMailbox, Effect: contracts.EffectAdmin,
			Params: []connector.OperationParam{
				mailboxParam(),
				{Name: paramGroupName, Help: "mail.param.group_name", Role: connector.ParamValue, Required: true},
			},
			MaxDataBytes: listDataBytes,
		}, groupRemove),
	}
}
