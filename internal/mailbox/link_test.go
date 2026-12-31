package mailbox

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func linkedOutgoing(names ...string) Outgoing {
	draft := Draft{}
	for _, name := range names {
		draft.Attachments = append(draft.Attachments, DraftAttachment{Name: name, Link: true})
	}
	return Queue("<id@example.test>", "<mid@example.test>", draft, time.Now(), time.Now())
}

func TestAQueuedMessageKeepsOneWaitingRecordPerLink(t *testing.T) {
	record := linkedOutgoing("a.pdf", "b.pdf")
	if len(record.Links) != 2 || record.Links[0].Name != "a.pdf" || record.Links[1].Stage != LinkWaiting {
		t.Fatalf("links = %+v, want two waiting records", record.Links)
	}
	plain := Queue("<id@example.test>", "<mid@example.test>", Draft{Attachments: []DraftAttachment{{Name: "c.txt"}}}, time.Now(), time.Now())
	if plain.HasLinks() {
		t.Fatalf("a plain attachment made a link record: %+v", plain.Links)
	}
}

func TestTheNextLinkDepositsThenSharesThenIsReady(t *testing.T) {
	record := linkedOutgoing("a.pdf")
	if next := record.NextLink(); next.Action != LinkDeposit || next.Index != 0 {
		t.Fatalf("NextLink = %v, %d, want a deposit of link 0", next.Action, next.Index)
	}
	record = record.StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "Herrscher/a-1f.pdf")
	if next := record.NextLink(); next.Action != LinkShare || next.Index != 0 {
		t.Fatalf("NextLink after the deposit = %v, %d, want a share", next.Action, next.Index)
	}
	record = record.StartShare(0, []string{"bob@partner.test"}).FinishShare(0, "https://drive.google.com/file/d/x", []string{"bob@partner.test"})
	if next := record.NextLink(); next.Action != LinkReady {
		t.Fatalf("NextLink after the share = %v, want ready", next.Action)
	}
}

func TestAStartedButUnfinishedDriveCallIsUnsettledAndNeverReplayed(t *testing.T) {
	deposit := linkedOutgoing("a.pdf").StartDeposit(0, "a-1f.pdf")
	if next := deposit.NextLink(); next.Action != LinkUnsettled {
		t.Fatalf("NextLink with a deposit started = %v, want unsettled", next.Action)
	}
	share := linkedOutgoing("a.pdf").StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "ref").StartShare(0, []string{"bob@partner.test"})
	if next := share.NextLink(); next.Action != LinkUnsettled {
		t.Fatalf("NextLink with a share started = %v, want unsettled", next.Action)
	}
}

func TestAnAlreadySharedLinkIsNeverDepositedOrSharedAgain(t *testing.T) {
	record := linkedOutgoing("a.pdf", "b.pdf").
		StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "ref-a").StartShare(0, []string{"bob@partner.test"}).FinishShare(0, "https://drive.google.com/a", []string{"bob@partner.test"})
	next := record.NextLink()
	action, index := next.Action, next.Index
	if action != LinkDeposit || index != 1 {
		t.Fatalf("NextLink after the first link = %v, %d, want a deposit of link 1 only", next.Action, next.Index)
	}
}

func TestRevocationNamesEveryFileAndItsAddresses(t *testing.T) {
	record := linkedOutgoing("a.pdf", "b.pdf").
		StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "ref-a").StartShare(0, []string{"bob@partner.test", "carl@partner.test"}).FinishShare(0, "https://drive.google.com/a", []string{"bob@partner.test", "carl@partner.test"})
	if got := record.Revocations(); len(got) != 1 || got[0].Ref != "ref-a" || !slices.Equal(got[0].Addresses, []string{"bob@partner.test", "carl@partner.test"}) {
		t.Fatalf("Revocations = %+v, want the first file and its two addresses", got)
	}
	if got := record.HeldAddresses(); !slices.Equal(got, []string{"bob@partner.test", "carl@partner.test"}) {
		t.Fatalf("HeldAddresses = %v", got)
	}
	left := record.WithoutGrants(0, []string{"bob@partner.test"})
	if got := left.HeldAddresses(); !slices.Equal(got, []string{"carl@partner.test"}) {
		t.Fatalf("HeldAddresses after a partial takeback = %v, want only carl", got)
	}
	if len(record.Revocations()) != 1 || record.Links[0].Grants[0] != "bob@partner.test" {
		t.Fatal("taking addresses back changed the original record")
	}
}

func TestAnUnknownShareTakesBackTheAskedAddresses(t *testing.T) {
	record := linkedOutgoing("a.pdf").StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "ref-a").StartShare(0, []string{"bob@partner.test"})
	if got := record.Revocations(); len(got) != 1 || !slices.Equal(got[0].Addresses, []string{"bob@partner.test"}) || got[0].Ref != "ref-a" {
		t.Fatalf("Revocations after an unknown share = %+v, want the asked address", got)
	}
	refused := record.NoteGrants(0, nil)
	if got := refused.Revocations(); len(got) != 0 {
		t.Fatalf("Revocations after a refused share with no grant = %+v, want none", got)
	}
}

func TestTheLinkLinesGoAtTheEndOfTheSentBodyOnly(t *testing.T) {
	lines := []LinkLine{{Name: "a.pdf", Link: "https://drive.google.com/a"}, {Name: "b.pdf", Link: "https://drive.google.com/b"}}
	got := AppendLinks("Bonjour", lines)
	want := "Bonjour\n\na.pdf : https://drive.google.com/a\nb.pdf : https://drive.google.com/b"
	if got != want {
		t.Fatalf("AppendLinks = %q, want %q", got, want)
	}
	if AppendLinks("Bonjour", nil) != "Bonjour" {
		t.Fatal("no link changed the body")
	}
	if AppendLinks("Bonjour\n", lines[:1]) != "Bonjour\n\na.pdf : https://drive.google.com/a" {
		t.Fatal("a body ending with one line break did not get a blank line before the links")
	}
}

func TestADepositNameTakesASuffixBeforeTheExtension(t *testing.T) {
	cases := map[string]string{
		"rapport.pdf":    "rapport-9a1f.pdf",
		"notes":          "notes-9a1f",
		"archive.tar.gz": "archive.tar-9a1f.gz",
	}
	for name, want := range cases {
		if got := DepositName(name, "9a1f"); got != want {
			t.Errorf("DepositName(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestALinkEntersABodyOnlyAsOneHTTPSLine(t *testing.T) {
	for _, raw := range []string{"http://drive.google.com/a", "drive.google.com/a", "https://", "https://a.test/x\nevil", "https://a.test/x\r", ""} {
		if _, err := ParseLink(raw); err == nil {
			t.Errorf("ParseLink(%q) accepted a link that cannot enter a body", raw)
		}
	}
	got, err := ParseLink("https://drive.google.com/file/d/x")
	if err != nil || got != "https://drive.google.com/file/d/x" {
		t.Fatalf("ParseLink = %q, %v, want the link", got, err)
	}
	var refusal *RefusalError
	if _, err := ParseLink("http://x"); !errors.As(err, &refusal) || refusal.Reason != ReasonBadLink {
		t.Fatalf("ParseLink refusal = %v, want ReasonBadLink", err)
	}
}

func TestAStaleSendIsUncertainOnlyAfterEveryShareFinished(t *testing.T) {
	waiting := linkedOutgoing("a.pdf")
	if waiting.StaleOutcome() != StaleReturned {
		t.Fatal("a stale message whose deposit never started is uncertain, want returned")
	}
	deposited := waiting.StartDeposit(0, "a-1f.pdf").FinishDeposit(0, "ref-a")
	if deposited.StaleOutcome() != StaleReturned || deposited.OpenLinkName() != "a-1f.pdf" {
		t.Fatalf("a stale message before its share = %v, %q, want returned with the drive name", deposited.StaleOutcome(), deposited.OpenLinkName())
	}
	shared := deposited.StartShare(0, []string{"bob@partner.test"}).FinishShare(0, "https://drive.google.com/a", []string{"bob@partner.test"})
	if shared.StaleOutcome() != StaleUncertain || shared.OpenLinkName() != "" {
		t.Fatalf("a stale message after its last share = %v, want uncertain", shared.StaleOutcome())
	}
	if linkedOutgoing().StaleOutcome() != StaleUncertain {
		t.Fatal("a stale message without links is uncertain")
	}
}
