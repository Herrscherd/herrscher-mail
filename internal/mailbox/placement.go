package mailbox

import "slices"

// Names of the system folders, shown to the operator and used to address a folder.
const (
	FolderInbox   = "inbox"
	folderStarred = "starred"
	FolderSnoozed = "snoozed"
	folderSent    = "sent"
	FolderDrafts  = "drafts"
	FolderArchive = ActionArchive
	FolderTrash   = ActionTrash
	FolderSpam    = "spam"
	FolderAll     = "all"
	DefaultFolder = FolderInbox
)

// Names of the states a message can show.
const (
	stateUnread   = "unread"
	stateStarred  = "starred"
	stateSnoozed  = "snoozed"
	stateInbox    = "inbox"
	stateArchived = "archived"
	stateTrashed  = "trashed"
	stateSpam     = "spam"
	stateSent     = "sent"
	stateDraft    = "draft"
)

func systemFolders() []string {
	return []string{FolderInbox, folderStarred, FolderSnoozed, folderSent, FolderDrafts, FolderArchive, FolderTrash, FolderSpam, FolderAll}
}

// Placement tells where a message sits: the user folders by label, and the messages waiting in a snooze.
type Placement struct {
	Names   map[string]string
	users   []string
	Snoozed Snoozes
}

// NewPlacement reads the user folders from the labels and the waiting messages from the snoozes.
func NewPlacement(labels []Label, snoozed Snoozes) Placement {
	names := make(map[string]string, len(labels))
	var users []string
	for _, item := range labels {
		names[item.ID] = item.Name
		if item.Type == UserLabelType {
			users = append(users, item.Name)
		}
	}
	return Placement{Names: names, users: users, Snoozed: snoozed}
}

// Known reports whether a folder is a system folder or one of the user folders.
func (p Placement) Known(folder string) bool {
	return slices.Contains(systemFolders(), folder) || p.userLabel(folder)
}

func (p Placement) userLabel(folder string) bool {
	for labelID, name := range p.Names {
		if folder == labelID || folder == name {
			return true
		}
	}
	return false
}

func (p Placement) trashedOrSpam(message Message) bool {
	return message.HasID(TrashLabel) || message.HasID(SpamLabel)
}

func (p Placement) waiting(message Message) bool {
	_, found := p.Snoozed[message.ID]
	return found
}

// In reports whether a message sits in a folder.
func (p Placement) In(message Message, folder string) bool {
	switch folder {
	case FolderAll:
		return true
	case FolderInbox:
		return message.HasID(InboxLabel) && !p.trashedOrSpam(message) && !p.waiting(message)
	case folderStarred:
		return message.Starred
	case FolderSnoozed:
		return p.waiting(message)
	case folderSent:
		return IsSent(message)
	case FolderDrafts:
		return message.HasID(DraftLabel)
	case FolderArchive:
		return !message.HasID(InboxLabel) && !p.trashedOrSpam(message) && !message.HasID(DraftLabel) && !message.HasID(SentLabel) && !p.waiting(message)
	case FolderTrash:
		return message.HasID(TrashLabel)
	case FolderSpam:
		return message.HasID(SpamLabel)
	}
	return message.HasLabel(p.Names, folder)
}

// States names the states a message shows.
func (p Placement) States(message Message) []string {
	var states []string
	flags := []struct {
		on   bool
		name string
	}{
		{message.Unread, stateUnread},
		{message.Starred, stateStarred},
		{p.waiting(message), stateSnoozed},
		{p.In(message, FolderInbox), stateInbox},
		{p.In(message, FolderArchive), stateArchived},
		{message.HasID(TrashLabel), stateTrashed},
		{message.HasID(SpamLabel), stateSpam},
		{message.HasID(SentLabel), stateSent},
		{message.HasID(DraftLabel), stateDraft},
	}
	for _, flag := range flags {
		if flag.on {
			states = append(states, flag.name)
		}
	}
	return states
}

// FolderCount is the number of messages in a folder and how many are unread.
type FolderCount struct {
	Name     string `json:"name"`
	Messages int    `json:"messages"`
	Unread   int    `json:"unread"`
}

// FolderCounts counts the messages and the unread ones in each system folder, then in each user folder.
func FolderCounts(messages []Message, placement Placement) []FolderCount {
	names := append(systemFolders(), placement.users...)
	counts := make([]FolderCount, 0, len(names))
	for _, name := range names {
		count := FolderCount{Name: name}
		for index := range messages {
			message := messages[index]
			if !placement.In(message, name) {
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
