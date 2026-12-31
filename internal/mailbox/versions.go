package mailbox

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

var versionMarker = regexp.MustCompile(`([ _.-]*(v\d+|\(\d+\))|[ _.-]+final)$`)

// Version is an attachment of an earlier message, with the message that carries it.
type Version struct {
	Message    Message
	Attachment Attachment
}

// VersionKey returns the lower-case name of a file with the version marker that ends its stem removed, so that names differing only by such a marker share one key.
func VersionKey(name string) string {
	lower := strings.ToLower(name)
	ext := path.Ext(lower)
	stem := strings.TrimSuffix(lower, ext)
	if stem == "" {
		stem, ext = lower, ""
	}
	for {
		shorter := versionMarker.ReplaceAllString(stem, "")
		if shorter == stem || shorter == "" {
			break
		}
		stem = shorter
	}
	return stem + ext
}

// FindPrevious returns the newest earlier message, other than a copy of current, that carries an attachment with the key, looking in the thread of current first and then among the messages of its sender; at the same date, the greater identifier is the earlier.
func FindPrevious(current Message, key string, messages []Message) (Version, bool) {
	earlier := make([]Message, 0, len(messages))
	for index := range messages {
		if !sameMessage(messages[index], current) && earlierThan(messages[index], current) {
			earlier = append(earlier, messages[index])
		}
	}
	NewestFirst(earlier)
	if version, found := newestCarrying(earlier, key, func(message Message) bool {
		return current.Thread != "" && message.Thread == current.Thread
	}); found {
		return version, true
	}
	sender, known := SenderAddress(current.From)
	if !known {
		return Version{}, false
	}
	return newestCarrying(earlier, key, func(message Message) bool {
		other, ok := SenderAddress(message.From)
		return ok && strings.EqualFold(other, sender)
	})
}

func earlierThan(first, second Message) bool {
	if !first.Date.Equal(second.Date) {
		return first.Date.Before(second.Date)
	}
	return first.ID > second.ID
}

func sameMessage(first, second Message) bool {
	return first.ID == second.ID || first.MessageID != "" && first.MessageID == second.MessageID
}

func newestCarrying(messages []Message, key string, accept func(Message) bool) (Version, bool) {
	for position := range messages {
		message := messages[position]
		if !accept(message) {
			continue
		}
		if index := slices.IndexFunc(message.Attachments, func(item Attachment) bool {
			return VersionKey(item.Name) == key
		}); index >= 0 {
			return Version{Message: message, Attachment: message.Attachments[index]}, true
		}
	}
	return Version{}, false
}
