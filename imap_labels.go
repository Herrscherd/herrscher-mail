package mail

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func systemLabelID(info imapFolderInfo) (string, bool) {
	switch {
	case strings.EqualFold(info.name, "INBOX"):
		return mailbox.InboxLabel, true
	case slices.Contains(info.attrs, imapAttrSent):
		return mailbox.SentLabel, true
	case slices.Contains(info.attrs, imapAttrDrafts):
		return mailbox.DraftLabel, true
	case slices.Contains(info.attrs, imapAttrTrash):
		return mailbox.TrashLabel, true
	case slices.Contains(info.attrs, imapAttrJunk):
		return mailbox.SpamLabel, true
	}
	return "", false
}

func folderLabelID(info imapFolderInfo) string {
	if id, system := systemLabelID(info); system {
		return id
	}
	return imapFolderLabelPrefix + info.name
}

func labelsFor(info imapFolderInfo, flags []string) []string {
	labels := []string{folderLabelID(info)}
	if !slices.Contains(flags, imapFlagSeen) {
		labels = append(labels, mailbox.UnreadLabel)
	}
	if slices.Contains(flags, imapFlagFlagged) {
		labels = append(labels, mailbox.StarredLabel)
	}
	return labels
}

func hasControlName(name string) bool {
	return strings.ContainsAny(name, "\r\n\x00")
}

func sortFolders(folders []imapFolderInfo) {
	rank := func(folder imapFolderInfo) int {
		if strings.EqualFold(folder.name, "INBOX") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(folders, func(a, b imapFolderInfo) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.name, b.name))
	})
}
