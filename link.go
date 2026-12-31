package mail

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	operationLink     = "link"
	operationUnlink   = "unlink"
	operationLinks    = "links"
	paramType         = "type"
	paramTarget       = "target"
	textType          = "Type"
	linkSession       = "session"
	linkIssue         = "issue"
	linkEvent         = "event"
	linkDrive         = "drive"
	linkProject       = "project"
	keyBadLinkType    = "mail.error.bad_link_type"
	keyBadSessionLink = "mail.error.bad_session_link"
	keyBadIssueLink   = "mail.error.bad_issue_link"
	keyBadEventLink   = "mail.error.bad_event_link"
	keyBadDriveLink   = "mail.error.bad_drive_link"
	keyBadProjectLink = "mail.error.bad_project_link"
	keyLinkTooLarge   = "mail.error.link_too_large"
	keyLinkTypeNeed   = "mail.error.link_type_needed"
	keyTooManyLinks   = "mail.error.too_many_links"
	keyLinksFull      = "mail.error.links_full"
	keyNoLink         = "mail.error.no_link"
	keyLinksUnread    = "mail.error.links_unreadable"
	keyLinksEmpty     = "mail.links.empty"
	keyLinksCut       = "mail.links.truncated"
	keyReadLink       = "mail.read.link"
	paramLinkLimit    = "Limit"
	paramTargetBytes  = "TargetBytes"
	paramMax          = "Max"
)

// ErrBadLinkType refuses a link type that is not one of the five.
var ErrBadLinkType = &messageError{text: "a link type is session, issue, event, drive or project", key: keyBadLinkType}

// ErrBadSessionLink refuses a session identifier with a space or a control character.
var ErrBadSessionLink = &messageError{text: "a session is an identifier without spaces or control characters", key: keyBadSessionLink}

// ErrBadIssueLink refuses a target that is neither owner/repo#number nor an https address of an issue or a pull request.
var ErrBadIssueLink = &messageError{text: "an issue is owner/repo#number, or an https address of an issue or a pull request", key: keyBadIssueLink}

// ErrBadEventLink refuses an event that is not a connection name, a colon and an identifier.
var ErrBadEventLink = &messageError{text: "an event is a connection name, a colon, then the event identifier, such as work:evt123", key: keyBadEventLink}

// ErrBadDriveLink refuses a drive folder that is not a connection name, a colon and a relative folder path without "..".
var ErrBadDriveLink = &messageError{text: "a drive folder is a connection name, a colon, then a relative path without .., such as main:Projects/2026", key: keyBadDriveLink}

// ErrBadProjectLink refuses a project name with a control character.
var ErrBadProjectLink = &messageError{text: "a project is a name without control characters", key: keyBadProjectLink}

// ErrLinkTooLarge refuses a target over the bound of bytes.
var ErrLinkTooLarge = &messageError{
	text:   fmt.Sprintf("a link target holds at most %d bytes", mailbox.MaxLinkTargetBytes),
	key:    keyLinkTooLarge,
	params: map[string]any{paramTargetBytes: mailbox.MaxLinkTargetBytes},
}

// ErrLinkTypeNeeded refuses a target given to the listing without its type, since a target is read in the form of its type.
var ErrLinkTypeNeeded = &messageError{text: "a link target is given with its type", key: keyLinkTypeNeed}

// ErrTooManyLinks refuses a link past the bound of links on one message.
var ErrTooManyLinks = &messageError{
	text:   fmt.Sprintf("a message holds at most %d links", mailbox.MaxLinksPerMessage),
	key:    keyTooManyLinks,
	params: map[string]any{paramLinkLimit: mailbox.MaxLinksPerMessage},
}

// ErrLinksFull refuses a link past the bound of links in the box.
var ErrLinksFull = &messageError{
	text:   fmt.Sprintf("the box holds at most %d links", mailbox.MaxLinksPerBox),
	key:    keyLinksFull,
	params: map[string]any{paramMax: mailbox.MaxLinksPerBox},
}

// ErrNoLink reports that the message has no link to the target.
var ErrNoLink = &messageError{text: "this message has no link to that target", key: keyNoLink}

// ErrLinksUnreadable reports a file of links that cannot be read, which is never rebuilt.
var ErrLinksUnreadable = &messageError{text: "the file of links cannot be read: it is kept as it is", key: keyLinksUnread}

type linkView struct {
	Type   string `json:"type"`
	Target string `json:"target"`
}

type linkChange struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Target string `json:"target"`
	Added  bool   `json:"added"`
}

type linkRemoval struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Target string `json:"target"`
}

type linkEntry struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Target  string `json:"target"`
	Subject string `json:"subject"`
}

type linksListing struct {
	Entries   []linkEntry `json:"entries"`
	Truncated bool        `json:"truncated"`
	Total     int         `json:"total"`
}

func linkViewsOf(set mailbox.LinkSet, identifier string) []linkView {
	var views []linkView
	for _, link := range set.Of(identifier) {
		views = append(views, linkView{Type: link.Type, Target: link.Target})
	}
	return views
}

func linksText(view connector.TextView) (string, error) {
	var listing linksListing
	if err := json.Unmarshal(view.Data, &listing); err != nil {
		return "", err
	}
	if len(listing.Entries) == 0 {
		return view.Text(keyLinksEmpty, map[string]any{textMailbox: view.Target.String()}), nil
	}
	lines := make([]string, 0, len(listing.Entries)+1)
	for index := range listing.Entries {
		entry := listing.Entries[index]
		lines = append(lines, entry.ID+"  "+entry.Type+"  "+entry.Target+"  "+entry.Subject)
	}
	if listing.Truncated {
		lines = append(lines, view.Text(keyLinksCut, map[string]any{textShown: len(listing.Entries), textTotal: listing.Total}))
	}
	return strings.Join(lines, "\n"), nil
}

func linkLines(view connector.TextView, links []linkView) []string {
	lines := make([]string, 0, len(links))
	for _, link := range links {
		lines = append(lines, view.Text(keyReadLink, map[string]any{textType: link.Type, textValue: link.Target}))
	}
	return lines
}

func (l *library) Links() (mailbox.LinkSet, error) {
	set, err := l.Store.Links()
	if err != nil {
		return nil, errors.Join(ErrLinksUnreadable, err)
	}
	return set, nil
}

func linkViewer(lib *library) (func(*fullMessage), error) {
	set, err := lib.Links()
	if err != nil && !errors.Is(err, disk.ErrCorrupt) {
		return nil, err
	}
	return func(view *fullMessage) {
		view.Links = linkViewsOf(set, view.ID)
		view.LinksUnreadable = err != nil
	}, nil
}
