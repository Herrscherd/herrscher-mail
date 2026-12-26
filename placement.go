package mail

import (
	"slices"
	"time"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	gmailInbox = "INBOX"
	gmailTrash = "TRASH"
	gmailSpam  = "SPAM"
	gmailSent  = "SENT"
	gmailDraft = "DRAFT"

	folderInbox   = "inbox"
	folderStarred = "starred"
	folderSnoozed = "snoozed"
	folderSent    = "sent"
	folderDrafts  = "drafts"
	folderArchive = "archive"
	folderTrash   = "trash"
	folderSpam    = "spam"
	folderAll     = "all"
	stateUnread   = "unread"
	stateStarred  = "starred"
	stateSnoozed  = "snoozed"
	stateInbox    = "inbox"
	stateArchived = "archived"
	stateTrashed  = "trashed"
	stateSpam     = "spam"
	stateSent     = "sent"
	stateDraft    = "draft"
	defaultFolder = folderInbox
	labelTypeUser = "user"
)

func systemFolders() []string {
	return []string{folderInbox, folderStarred, folderSnoozed, folderSent, folderDrafts, folderArchive, folderTrash, folderSpam, folderAll}
}

type placement struct {
	names      map[string]string
	users      []string
	snoozed    map[string]time.Time
	unreadable error
}

func isSent(message mailbox.Message) bool {
	return message.HasID(gmailSent)
}

func (p placement) known(folder string) bool {
	return slices.Contains(systemFolders(), folder) || p.userLabel(folder)
}

func (p placement) userLabel(folder string) bool {
	for labelID, name := range p.names {
		if folder == labelID || folder == name {
			return true
		}
	}
	return false
}

func (p placement) trashedOrSpam(message mailbox.Message) bool {
	return message.HasID(gmailTrash) || message.HasID(gmailSpam)
}

func (p placement) waiting(message mailbox.Message) bool {
	_, found := p.snoozed[message.ID]
	return found
}

func (p placement) in(message mailbox.Message, folder string) bool {
	switch folder {
	case folderAll:
		return true
	case folderInbox:
		return message.HasID(gmailInbox) && !p.trashedOrSpam(message) && !p.waiting(message)
	case folderStarred:
		return message.Starred
	case folderSnoozed:
		return p.waiting(message)
	case folderSent:
		return isSent(message)
	case folderDrafts:
		return message.HasID(gmailDraft)
	case folderArchive:
		return !message.HasID(gmailInbox) && !p.trashedOrSpam(message) && !message.HasID(gmailDraft) && !message.HasID(gmailSent) && !p.waiting(message)
	case folderTrash:
		return message.HasID(gmailTrash)
	case folderSpam:
		return message.HasID(gmailSpam)
	}
	return message.HasLabel(p.names, folder)
}

func (p placement) states(message mailbox.Message) []string {
	var states []string
	flags := []struct {
		on   bool
		name string
	}{
		{message.Unread, stateUnread},
		{message.Starred, stateStarred},
		{p.waiting(message), stateSnoozed},
		{p.in(message, folderInbox), stateInbox},
		{p.in(message, folderArchive), stateArchived},
		{message.HasID(gmailTrash), stateTrashed},
		{message.HasID(gmailSpam), stateSpam},
		{message.HasID(gmailSent), stateSent},
		{message.HasID(gmailDraft), stateDraft},
	}
	for _, flag := range flags {
		if flag.on {
			states = append(states, flag.name)
		}
	}
	return states
}

type folderCount struct {
	Name     string `json:"name"`
	Messages int    `json:"messages"`
	Unread   int    `json:"unread"`
}

func (a *account) placement() (placement, error) {
	layout, err := a.placementForEdit()
	if err != nil {
		return placement{}, err
	}
	return layout, layout.unreadable
}

func (a *account) placementForEdit() (placement, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return placement{}, err
	}
	return lib.layout()
}

func (l *library) layout() (placement, error) {
	labels, err := l.labels()
	if err != nil {
		return placement{}, err
	}
	names := make(map[string]string, len(labels))
	var users []string
	for _, item := range labels {
		names[item.ID] = item.Name
		if item.Type == labelTypeUser {
			users = append(users, item.Name)
		}
	}
	dates, snoozesErr := l.snoozeDates()
	return placement{names: names, users: users, snoozed: dates, unreadable: snoozesErr}, nil
}

func folderCounts(messages []mailbox.Message, layout placement) []folderCount {
	names := append(systemFolders(), layout.users...)
	counts := make([]folderCount, 0, len(names))
	for _, name := range names {
		count := folderCount{Name: name}
		for index := range messages {
			message := messages[index]
			if !layout.in(message, name) {
				continue
			}
			count.Messages++
			if message.Unread {
				count.Unread++
			}
		}
		counts = append(counts, count)
	}
	return counts
}
