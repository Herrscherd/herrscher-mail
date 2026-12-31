package mail

import (
	"testing"
)

func TestALinkFollowsItsMessageMovedWithCOPYUID(t *testing.T) {
	box := newCarryBox(t)
	lib, err := box.a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeLink(lib, box.message, linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	lib, err = box.a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Links()
	if err != nil {
		t.Fatal(err)
	}
	if got := set.Of(box.message.ID); len(got) != 1 || !lib.Has(box.message.ID) {
		t.Fatalf("links of the moved message = %+v, stored %v, want the link kept with the message", got, lib.Has(box.message.ID))
	}
}

func TestALinkStaysOnTheOldIdentityAfterAMoveWithoutCOPYUID(t *testing.T) {
	box := newCarryBox(t)
	box.fake.setCopyUIDOmitted(true)
	lib, err := box.a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writeLink(lib, box.message, linkSession, linkSession1); err != nil {
		t.Fatal(err)
	}
	if err := box.archive(t, box.message.ID); err != nil {
		t.Fatalf("archive = %v, want nil", err)
	}
	syncIMAP(t, box.a)

	lib, err = box.a.openLibrary()
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Links()
	if err != nil {
		t.Fatal(err)
	}
	if lib.Has(box.message.ID) || len(set.Of(box.message.ID)) != 1 {
		t.Fatalf("old identity stored %v with %d links, want it gone and its link left behind", lib.Has(box.message.ID), len(set.Of(box.message.ID)))
	}
}
