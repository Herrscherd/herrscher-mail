package mailbox

import "testing"

func TestTrashedMessageIsNotCountedInInbox(t *testing.T) {
	var placement Placement
	message := Message{ID: "m1", LabelIDs: []string{InboxLabel, TrashLabel}}
	if placement.In(message, FolderInbox) {
		t.Fatal("a trashed message counted in the inbox, want it only in the trash")
	}
	if !placement.In(message, FolderTrash) {
		t.Fatal("a trashed message missing from the trash")
	}
}

func TestSnoozedMessageIsNotCountedInInbox(t *testing.T) {
	placement := Placement{Snoozed: Snoozes{"m1": {}}}
	message := Message{ID: "m1", LabelIDs: []string{InboxLabel}}
	if placement.In(message, FolderInbox) {
		t.Fatal("a snoozed message counted in the inbox, want it only in the snoozed folder")
	}
	if !placement.In(message, FolderSnoozed) {
		t.Fatal("a snoozed message missing from the snoozed folder")
	}
}

func TestSnoozedMessageIsNotArchived(t *testing.T) {
	message := Message{ID: "m1"}
	if (Placement{Snoozed: Snoozes{"m1": {}}}).In(message, FolderArchive) {
		t.Fatal("a snoozed message counted in the archive, want it only in the snoozed folder")
	}
	if !(Placement{}).In(message, FolderArchive) {
		t.Fatal("a message without a system label missing from the archive")
	}
}
