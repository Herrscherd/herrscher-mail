package mailbox

import (
	"maps"
	"slices"
	"strings"
)

const unreadableNoticePrefix = "unreadable:"

// Notice is a message for the operator, identified so that a repeated raise changes nothing; Key names its catalogue text and Params fill it.
type Notice struct {
	ID       string         `json:"id"`
	Key      string         `json:"key"`
	Params   map[string]any `json:"params,omitempty"`
	Withdraw bool           `json:"withdraw,omitempty"`
}

// NoticeState holds the notices waiting for the operator, the seen unreadable ones and the follow-up notices already raised.
type NoticeState struct {
	Pending   []Notice          `json:"pending"`
	Seen      []string          `json:"seen"`
	Delivered map[string]bool   `json:"delivered,omitempty"`
	Notified  map[string]string `json:"notified,omitempty"`
}

// UnreadableNoticeID names the notice of a stored message that cannot be read.
func UnreadableNoticeID(identifier string) string {
	return unreadableNoticePrefix + identifier
}

func isUnreadableNotice(id string) bool {
	return strings.HasPrefix(id, unreadableNoticePrefix)
}

// Raise adds a notice unless the operator has seen it or it already waits, and tells whether it was added.
func (s *NoticeState) Raise(notice Notice) bool {
	if slices.Contains(s.Seen, notice.ID) || s.waiting(notice.ID) {
		return false
	}
	s.Pending = append(s.Pending, notice)
	return true
}

// Replace puts a notice in place of the waiting one with the same identifier.
func (s *NoticeState) Replace(notice Notice) {
	s.Pending = append(s.withoutPending(notice.ID), notice)
}

// Deliver records which waiting notices were handed to the operator, and in which form, and tells whether that record changed.
func (s *NoticeState) Deliver(pending []Notice) bool {
	delivered := make(map[string]bool, len(pending))
	for index := range pending {
		delivered[pending[index].ID] = pending[index].Withdraw
	}
	if maps.Equal(delivered, s.Delivered) {
		return false
	}
	s.Delivered = delivered
	return true
}

// Acknowledge clears the acknowledged notices that were handed over in their current form, and keeps an unreadable one as seen.
func (s *NoticeState) Acknowledge(ids []string) bool {
	var pending []Notice
	for _, item := range s.Pending {
		if slices.Contains(ids, item.ID) && s.deliveredAs(item) {
			if isUnreadableNotice(item.ID) {
				s.Seen = append(s.Seen, item.ID)
			}
			continue
		}
		pending = append(pending, item)
	}
	cleared := len(pending) != len(s.Pending)
	s.Pending = pending
	return cleared
}

// PruneSeen forgets the seen notices of stored messages that are no longer unreadable, and tells whether any was forgotten.
func (s *NoticeState) PruneSeen(unreadable []string) bool {
	live := make([]string, 0, len(unreadable))
	for _, name := range unreadable {
		live = append(live, UnreadableNoticeID(name))
	}
	kept := slices.DeleteFunc(slices.Clone(s.Seen), func(id string) bool { return !slices.Contains(live, id) })
	pruned := len(kept) != len(s.Seen)
	s.Seen = kept
	return pruned
}

// WithdrawFollowups withdraws the follow-up notices whose send was answered, removed or moved, and never one the operator has not read yet.
func (s *NoticeState) WithdrawFollowups(settlement FollowSettlement) bool {
	changed := false
	for key, noticeID := range s.Notified {
		if settlement.Current[key] == noticeID || settlement.Unread(key) {
			continue
		}
		s.Replace(Notice{ID: noticeID, Withdraw: true})
		delete(s.Notified, key)
		changed = true
	}
	return changed
}

// RaiseFollowups raises the due follow-ups not yet notified, each as the notice that build returns for it.
func (s *NoticeState) RaiseFollowups(due []FollowTrack, build func(FollowTrack) Notice) bool {
	changed := false
	for position := range due {
		key := SendKey(due[position].Message)
		if _, notified := s.Notified[key]; notified {
			continue
		}
		if s.Notified == nil {
			s.Notified = make(map[string]string)
		}
		notice := build(due[position])
		s.Replace(notice)
		s.Notified[key] = notice.ID
		changed = true
	}
	return changed
}

func (s *NoticeState) waiting(id string) bool {
	return slices.ContainsFunc(s.Pending, func(item Notice) bool { return item.ID == id })
}

func (s *NoticeState) withoutPending(id string) []Notice {
	return slices.DeleteFunc(s.Pending, func(item Notice) bool { return item.ID == id })
}

func (s *NoticeState) deliveredAs(item Notice) bool {
	withdraw, delivered := s.Delivered[item.ID]
	return delivered && withdraw == item.Withdraw
}
