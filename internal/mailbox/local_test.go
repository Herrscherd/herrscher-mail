package mailbox

import (
	"strings"
	"testing"
)

func TestLocalActionsAreTokensOfTheirOwnKind(t *testing.T) {
	cases := map[string]LocalAction{
		"file-pdf":        {Kind: LocalPDF},
		"project:Dossier": {Kind: LocalProject, Name: "Dossier"},
		"group:achats":    {Kind: LocalGroup, Name: "achats"},
	}
	for token, want := range cases {
		got, ok := ParseLocalAction(token)
		if !ok || got != want {
			t.Errorf("ParseLocalAction(%q) = %+v, %t, want %+v", token, got, ok, want)
		}
	}
	for _, token := range []string{"star", "label:Projets", "archive", "file-pdf:x", "group"} {
		if _, ok := ParseLocalAction(token); ok {
			t.Errorf("ParseLocalAction(%q) is local, want a label or fixed action", token)
		}
	}
}

func TestGroupNamesAreCleanTextOfBoundedSize(t *testing.T) {
	for _, name := range []string{"a\u200bb", "a\x01b", " achats", "achats ", "", strings.Repeat("x", MaxGroupNameBytes+1), "a\u00a0", "\u202eb"} {
		if CleanName(name, MaxGroupNameBytes) {
			t.Errorf("CleanName(%q) = true, want refused", name)
		}
	}
	if !CleanName("achats-été", MaxGroupNameBytes) {
		t.Error("CleanName refuses a plain name with accents")
	}
}

func TestAPDFIsRecognisedByItsTypeAndItsSignature(t *testing.T) {
	if !IsPDFType("application/pdf; name=x.pdf") || IsPDFType("text/plain") {
		t.Error("IsPDFType must read the media type, not a name")
	}
	if !IsPDFContent([]byte("%PDF-1.7 x")) || IsPDFContent([]byte("PK\x03\x04 zip")) {
		t.Error("IsPDFContent must read the signature")
	}
}

func TestDueFitsTheFileAndByteBudgetsAndAlwaysMakesProgress(t *testing.T) {
	set := DepositSet{
		{Message: "m1", Stage: DepositWaiting, Size: 10},
		{Message: "m2", Stage: DepositDone, Size: 1},
		{Message: "m3", Stage: DepositWaiting, Size: 30},
		{Message: "m4", Stage: DepositWaiting, Size: 10},
	}
	if got := set.Due(2, 100); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Errorf("Due(2, 100) = %v, want the two waiting records in order", got)
	}
	if got := set.Due(5, 25); len(got) != 1 || got[0] != 0 {
		t.Errorf("Due(5, 25) = %v, want only the first record that fits the bytes", got)
	}
	if got := set.Due(5, 1); len(got) != 1 {
		t.Errorf("Due(5, 1) = %v, want the first record anyway so a pass makes progress", got)
	}
}

func TestEvictionKeepsOnlyTheMessagesWhosePDFIsNotSettled(t *testing.T) {
	set := DepositSet{
		{Message: "waiting", Stage: DepositWaiting},
		{Message: "done", Stage: DepositDone},
		{Message: "unknown", Stage: DepositUnknown},
	}
	kept := set.Protected()
	if len(kept) != 1 || kept[0] != "waiting" {
		t.Errorf("Protected() = %v, want only the message whose PDF is not settled", kept)
	}
}

func TestExclusionReadsTheDomainsKeptWithAGroupMember(t *testing.T) {
	exclusions, err := ParseExclusions("bank.example")
	if err != nil {
		t.Fatal(err)
	}
	member := Member{Group: "g", Message: "m", Domains: []string{"shop.example"}}
	if member.ExcludedBy(exclusions) {
		t.Error("a member of another domain is excluded")
	}
	cut := Member{Group: "g", Message: "m", DomainsCut: true}
	if !cut.ExcludedBy(exclusions) {
		t.Error("a member whose domains were cut is not excluded")
	}
	bank := Member{Group: "g", Message: "m", Domains: []string{"mail.bank.example"}}
	if !bank.ExcludedBy(exclusions) {
		t.Error("a subdomain of an excluded domain is not excluded")
	}
}

func TestGroupLimitsSeparateNewGroupsFromNewMembers(t *testing.T) {
	var full MemberSet
	for index := range MaxGroups {
		full = append(full, Member{Group: string(rune('a'+index%26)) + string(rune('a'+index/26)), Message: "m"})
	}
	if full.HasRoom("zz") {
		t.Error("HasRoom of a new group past the bound = true, want refused")
	}
	if !full.HasRoom(full[0].Group) {
		t.Error("HasRoom of a known group = false, want accepted")
	}
}

func TestPDFDepositNamesKeepTheExtensionAndFitTheBound(t *testing.T) {
	long := PDFDepositName(strings.Repeat("é", 200))
	if len(long) > MaxDepositName || !strings.HasSuffix(long, ".pdf") {
		t.Errorf("PDFDepositName of a long name = %q (%d bytes), want at most %d bytes and .pdf", long, len(long), MaxDepositName)
	}
}

func TestAFullBoxDropsTheMemberFiledFirst(t *testing.T) {
	full := make(MemberSet, MaxGroupMembers)
	full[0].Message, full[1].Message = "first", "second"
	filed := full.File(Member{Group: "g", Message: "new"})
	if len(filed) != MaxGroupMembers || filed[0].Message != "second" || filed[len(filed)-1].Message != "new" {
		t.Fatalf("File() keeps %d members from %q to %q, want the first one dropped", len(filed), filed[0].Message, filed[len(filed)-1].Message)
	}
}

func TestAFullTrackingDropsTheOldestSettledPDFAndRefusesOnlyWhenAllWait(t *testing.T) {
	free := func(Deposit) bool { return false }
	full := make(DepositSet, MaxDeposits)
	for index := range full {
		full[index].Stage = DepositWaiting
	}
	if _, ok := full.Room(free); ok {
		t.Fatal("Room() = true while every record waits, want a refusal")
	}
	full[3].Stage, full[7].Stage = DepositDone, DepositUnknown
	full[1].Stage, full[1].Message = DepositUnreadable, "noticed"
	full[4].Message = "next"
	roomy, ok := full.Room(func(deposit Deposit) bool { return deposit.Message == "noticed" })
	if !ok || len(roomy) != MaxDeposits-1 || roomy[3].Message != "next" {
		t.Fatalf("Room() = %d records, %t, want the oldest settled one dropped", len(roomy), ok)
	}
}

func TestAPostponedPDFGoesBehindTheOthers(t *testing.T) {
	set := DepositSet{{Message: "a", Part: "1"}, {Message: "b", Part: "1"}}
	if got := set.Postpone("a", "1"); len(got) != 2 || got[0].Message != "b" || got[1].Message != "a" {
		t.Fatalf("Postpone() = %+v, want b then a", got)
	}
}
