package mailbox

import "time"

// Protected is the set of message identifiers that eviction never drops.
type Protected map[string]struct{}

// Protect adds identifiers to the set.
func (p Protected) Protect(identifiers ...string) {
	for _, identifier := range identifiers {
		p[identifier] = struct{}{}
	}
}

// Holds reports whether the set keeps the message.
func (p Protected) Holds(identifier string) bool {
	_, held := p[identifier]
	return held
}

// Eviction is the messages an eviction drops, and the horizon they leave behind.
type Eviction struct {
	Victims []Message
	Horizon time.Time
}

// Evict chooses the oldest messages to drop until limit remain, sparing starred and protected ones. newestFirst lists the messages newest first.
func Evict(newestFirst []Message, limit int, protected Protected) Eviction {
	var eviction Eviction
	remaining := len(newestFirst)
	for index := len(newestFirst) - 1; index >= 0 && remaining > limit; index-- {
		message := newestFirst[index]
		if message.Starred || protected.Holds(message.ID) {
			continue
		}
		eviction.Victims = append(eviction.Victims, message)
		remaining--
	}
	eviction.Horizon = latestDate(eviction.Victims)
	return eviction
}

func latestDate(messages []Message) time.Time {
	var latest time.Time
	for index := range messages {
		if messages[index].Date.After(latest) {
			latest = messages[index].Date
		}
	}
	return latest
}
