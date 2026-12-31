package mail

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Herrscherd/herrscher-mail/internal/imap"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	imapFolderLabelPrefix  = "folder:"
	imapKeywordLabelPrefix = "keyword:"
	imapFlagSeen           = `\seen`
	imapFlagFlagged        = `\flagged`
	imapAttrSent           = `\sent`
	imapAttrDrafts         = `\drafts`
	imapAttrTrash          = `\trash`
	imapAttrJunk           = `\junk`
)

func systemLabelID(info imap.Folder) (string, bool) {
	switch {
	case strings.EqualFold(info.Name, "INBOX"):
		return mailbox.InboxLabel, true
	case slices.Contains(info.Attrs, imapAttrSent):
		return mailbox.SentLabel, true
	case slices.Contains(info.Attrs, imapAttrDrafts):
		return mailbox.DraftLabel, true
	case slices.Contains(info.Attrs, imapAttrTrash):
		return mailbox.TrashLabel, true
	case slices.Contains(info.Attrs, imapAttrJunk):
		return mailbox.SpamLabel, true
	}
	return "", false
}

func folderLabelID(info imap.Folder) string {
	if id, system := systemLabelID(info); system {
		return id
	}
	return imapFolderLabelPrefix + info.Name
}

func labelsFor(info imap.Folder, flags []string) []string {
	labels := []string{folderLabelID(info)}
	if !slices.Contains(flags, imapFlagSeen) {
		labels = append(labels, mailbox.UnreadLabel)
	}
	if slices.Contains(flags, imapFlagFlagged) {
		labels = append(labels, mailbox.StarredLabel)
	}
	for _, keyword := range keywordsOf(flags) {
		labels = append(labels, imapKeywordLabelPrefix+keyword)
	}
	return labels
}

func keywordsOf(flags []string) []string {
	var keywords []string
	for _, flag := range flags {
		if !strings.HasPrefix(flag, `\`) && !strings.HasPrefix(flag, "$") {
			keywords = append(keywords, flag)
		}
	}
	return keywords
}

func keywordName(label string) (string, bool) {
	return strings.CutPrefix(label, imapKeywordLabelPrefix)
}

func isIMAPAtom(name string) bool {
	if name == "" || strings.HasPrefix(name, "$") {
		return false
	}
	for index := range len(name) {
		character := name[index]
		if character <= ' ' || character >= 0x7f || strings.IndexByte(`(){%*"\]`, character) >= 0 {
			return false
		}
	}
	return true
}

func hasControlName(name string) bool {
	return strings.ContainsAny(name, "\r\n\x00")
}

func sortFolders(folders []imap.Folder) {
	rank := func(folder imap.Folder) int {
		if strings.EqualFold(folder.Name, "INBOX") {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(folders, func(a, b imap.Folder) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.Name, b.Name))
	})
}
