package mailbox

import (
	"slices"
	"testing"
	"time"
)

func newestFirst(messages ...Message) []Message {
	slices.Reverse(messages)
	return messages
}

func datedMessage(id string, hours int) Message {
	return Message{ID: id, Date: evictDate(hours)}
}

func evictDate(hours int) time.Time {
	return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(hours) * time.Hour)
}

func victimIDs(eviction Eviction) []string {
	var ids []string
	for index := range eviction.Victims {
		ids = append(ids, eviction.Victims[index].ID)
	}
	return ids
}

func TestEvictionChoosesTheOldestMessagesUntilTheLimit(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1), datedMessage("3", 2), datedMessage("4", 3))
	got := victimIDs(Evict(messages, 2, nil))
	if !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("victims %v, want the two oldest", got)
	}
}

func TestEvictionChoosesNothingWhenTheLimitIsNotExceeded(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1))
	if got := victimIDs(Evict(messages, 2, nil)); len(got) != 0 {
		t.Fatalf("victims %v at the limit, want none", got)
	}
}

func TestEvictionNeverChoosesAStarredMessage(t *testing.T) {
	starred := datedMessage("1", 0)
	starred.Starred = true
	messages := newestFirst(starred, datedMessage("2", 1), datedMessage("3", 2))
	got := victimIDs(Evict(messages, 1, nil))
	if !slices.Equal(got, []string{"2", "3"}) {
		t.Fatalf("victims %v, want the starred 1 spared", got)
	}
}

func TestEvictionNeverChoosesAProtectedMessage(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1), datedMessage("3", 2))
	protected := Protected{}
	protected.Protect("1")
	got := victimIDs(Evict(messages, 1, protected))
	if !slices.Equal(got, []string{"2", "3"}) {
		t.Fatalf("victims %v, want the protected 1 spared", got)
	}
}

func TestEvictionStopsAtTheLimitEvenWhenProtectedMessagesRemain(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1), datedMessage("3", 2))
	protected := Protected{}
	protected.Protect("3")
	got := victimIDs(Evict(messages, 2, protected))
	if !slices.Equal(got, []string{"1"}) {
		t.Fatalf("victims %v, want only the oldest one", got)
	}
}

func TestTheHorizonIsTheLatestDateOfTheVictims(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 5), datedMessage("3", 9))
	eviction := Evict(messages, 1, nil)
	if want := evictDate(5); !eviction.Horizon.Equal(want) {
		t.Fatalf("horizon %v, want %v", eviction.Horizon, want)
	}
}

func TestTheHorizonIsZeroWhenNothingIsEvicted(t *testing.T) {
	if eviction := Evict(nil, 1, nil); !eviction.Horizon.IsZero() {
		t.Fatalf("horizon %v with no victim, want zero", eviction.Horizon)
	}
}

func TestEvictionChoosesNothingWhenEveryMessageIsProtected(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1))
	protected := Protected{}
	protected.Protect("1", "2")
	eviction := Evict(messages, 1, protected)
	if got := victimIDs(eviction); len(got) != 0 {
		t.Errorf("victims %v among protected messages, want none", got)
	}
	if !eviction.Horizon.IsZero() {
		t.Errorf("horizon %v with no victim, want zero", eviction.Horizon)
	}
}

func TestALimitOfZeroEvictsEveryMessageNotSpared(t *testing.T) {
	messages := newestFirst(datedMessage("1", 0), datedMessage("2", 1))
	if got := victimIDs(Evict(messages, 0, nil)); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("victims %v at a limit of zero, want both", got)
	}
}
