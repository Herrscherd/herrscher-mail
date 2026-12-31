package mail

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"
	"github.com/Herrscherd/herrscher-rclone-drive/driveapi"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func pdfBytes() []byte {
	return []byte("%PDF-1.4 facture")
}

type journalDrive struct {
	*fakeDrive

	before func()
}

func (d journalDrive) Deposit(ctx context.Context, deposit driveapi.Deposit) (driveapi.StoredFile, error) {
	if d.before != nil {
		d.before()
	}
	return d.fakeDrive.Deposit(ctx, deposit)
}

func mailRoot(config connector.Config) string {
	return filepath.Join(config.Dir, config.Instance.String())
}

func pdfFile(name string, data []byte) testFile {
	return testFile{part: "1", name: name, mediaType: "application/pdf", data: data}
}

func localMailbox(t *testing.T, peers connector.PeerResolver, drive string) (*fakeGmail, *connector.Instance, *connector.Connector, connector.Config) {
	t.Helper()
	return localMailboxOn(t, peers, drive, disk.OSFiles())
}

func localMailboxOn(t *testing.T, peers connector.PeerResolver, drive string, files disk.Files) (*fakeGmail, *connector.Instance, *connector.Connector, connector.Config) {
	t.Helper()
	fake := newFakeGmail()
	fake.labels = []mailbox.Label{{ID: "Label_1", Name: "Projets", Type: "user"}}
	conn, config := mailboxConfigWith(t, fake, "bank.example", files, time.Now)
	config.Settings.Settings[settingDrive] = drive
	config.Peers = peers
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	instance, err := conn.Build(context.Background(), config, tokenSecrets{token: fake.token})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	return fake, instance, conn, config
}

func heldNotices(t *testing.T, config connector.Config) []mailbox.Notice {
	t.Helper()
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	state, err := lib.Notices()
	if err != nil {
		t.Fatal(err)
	}
	return state.Pending
}

func noticeIDs(notices []mailbox.Notice) []string {
	ids := make([]string, 0, len(notices))
	for _, notice := range notices {
		ids = append(ids, notice.ID)
	}
	return ids
}

func storedDeposits(t *testing.T, config connector.Config) mailbox.DepositSet {
	t.Helper()
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Deposits()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func storedMembers(t *testing.T, config connector.Config) mailbox.MemberSet {
	t.Helper()
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Members()
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func storedP1Links(t *testing.T, config connector.Config) mailbox.LinkSet {
	t.Helper()
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	set, err := lib.Links()
	if err != nil {
		t.Fatal(err)
	}
	return set.Of("p1")
}

func TestPDFIsDepositedOnceAndLinkedWithTheJournalWrittenFirst(t *testing.T) {
	drive := newFakeDrive()
	var stages []mailbox.DepositStage
	var config connector.Config
	peer := journalDrive{fakeDrive: drive, before: func() {
		for _, record := range storedDeposits(t, config) {
			stages = append(stages, record.Stage)
		}
	}}
	var fake *fakeGmail
	var instance *connector.Instance
	var conn *connector.Connector
	fake, instance, conn, config = localMailbox(t, fakePeers{value: peer}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 1 {
		t.Fatalf("deposits = %d, want exactly one across two passes", got)
	}
	if !slices.Contains(stages, mailbox.DepositDepositing) {
		t.Errorf("stages seen by the drive = %v, want the decision written before the call", stages)
	}
	links := storedP1Links(t, config)
	if len(links) != 1 || links[0].Type != linkDrive {
		t.Errorf("links of p1 = %+v, want one drive link", links)
	}
	if drive.shares != 0 {
		t.Errorf("shares = %d, a PDF rule never shares", drive.shares)
	}
}

func TestPDFIsRecognisedByTypeAndSignatureNotByName(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("good", "Shop <a@shop.example>", ruleFuture(), pdfFile("bon.pdf", pdfBytes()))
	fake.addWithFiles("text", "Shop <a@shop.example>", ruleFuture(), pdfFile("faux.pdf", []byte("hello")))
	fake.addWithFiles("name", "Shop <a@shop.example>", ruleFuture(), testFile{part: "1", name: "autre.pdf", mediaType: "text/plain", charset: "utf-8", data: pdfBytes()})
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 1 {
		t.Errorf("deposits = %d, want only the PDF whose type and bytes agree", got)
	}
	if ids := noticeIDs(heldNotices(t, config)); !slices.Contains(ids, depositNoticeID("unreadable", "text", "1")) {
		t.Errorf("notices = %v, want the unreadable PDF named", ids)
	}
}

func TestUnknownDepositOutcomeIsNeverReplayed(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = errors.New("connection reset by peer")
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	drive.depositErr = nil
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 1 {
		t.Errorf("deposits = %d, an unknown outcome is never sent again", got)
	}
	if ids := noticeIDs(heldNotices(t, config)); !slices.Contains(ids, depositNoticeID("unknown", "p1", "1")) {
		t.Errorf("notices = %v, want the unknown outcome named", ids)
	}
	if err := syncErr(conn, config, fake); err != nil {
		t.Errorf("sync error = %v, want none", err)
	}
}

func TestDepositRefusedBeforeSendingIsRetriedNextPass(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = connector.ErrUnsent
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	if err := syncErr(conn, config, fake); !errors.Is(err, ErrDepositRetry) {
		t.Fatalf("first pass error = %v, want ErrDepositRetry", err)
	}
	drive.depositErr = nil
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 2 {
		t.Errorf("deposit attempts = %d, want the refused PDF tried again by the next pass", got)
	}
	if links := storedP1Links(t, config); len(links) != 1 {
		t.Errorf("links of p1 = %+v, want the drive link once the retry succeeds", links)
	}
}

func TestAFileThatIsNotAPDFIsReportedOnceAndNeverDeposited(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("bad", "Shop <a@shop.example>", ruleFuture(), pdfFile("casse.pdf", []byte("pas un pdf")))
	filePDFs(t, instance, config)
	ruleSync(t, conn, config, fake)
	if ids := noticeIDs(heldNotices(t, config)); !slices.Contains(ids, depositNoticeID("unreadable", "bad", "1")) {
		t.Fatalf("notices = %v, want the file named", ids)
	}
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.updateNotices(func(state *mailbox.NoticeState) bool {
		state.Deliver(state.Pending)
		return state.Acknowledge(noticeIDs(state.Pending))
	}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if ids := noticeIDs(heldNotices(t, config)); len(ids) != 0 {
		t.Errorf("notices after the operator saw it = %v, want none again", ids)
	}
	if got := drive.depositCount(); got != 0 {
		t.Errorf("deposits = %d, want none", got)
	}
}

func filePDFs(t *testing.T, instance *connector.Instance, config connector.Config) {
	t.Helper()
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
}

func TestAPDFTheServerFailsToGiveIsReadAgainByTheNextPass(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	filePDFs(t, instance, config)
	fake.attachmentStatus = http.StatusForbidden
	if err := syncErr(conn, config, fake); err == nil {
		t.Fatal("sync succeeded although the PDF could not be read, want the failure reported")
	}
	if ids := noticeIDs(heldNotices(t, config)); len(ids) != 0 {
		t.Fatalf("notices = %v, want none for a failure that passes", ids)
	}
	fake.attachmentStatus = 0
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 1 {
		t.Fatalf("deposits = %d, want the PDF deposited once the server gives it", got)
	}
}

func TestADepositCutByAStopIsReportedAndNeverReplayed(t *testing.T) {
	drive := newFakeDrive()
	_, _, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	cut := mailbox.Deposit{Message: "p1", Part: "1", Name: "facture.pdf", Deposit: "facture-0a1b2c3d.pdf", Stage: mailbox.DepositDepositing}
	if err := lib.SaveDeposits(mailbox.DepositSet{cut}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, newFakeGmail())
	notices := heldNotices(t, config)
	if len(notices) != 1 || notices[0].ID != depositNoticeID("unknown", "p1", "1") || notices[0].Params[paramLinkFile] != "facture-0a1b2c3d.pdf" {
		t.Fatalf("notices = %+v, want one that names the file as the drive may hold it", notices)
	}
	if got := drive.depositCount(); got != 0 {
		t.Fatalf("deposits = %d, want no replay", got)
	}
}

func TestADriveThatCannotShareStillTakesPDFs(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: depositOnly{drive: drive}}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	filePDFs(t, instance, config)
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != 1 {
		t.Fatalf("deposits = %d, want one: filing a PDF shares nothing", got)
	}
}

func TestARemovedGroupLeavesTheOthersAndTheMessages(t *testing.T) {
	_, instance, _, config := localMailbox(t, nil, "")
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.SaveMembers(mailbox.MemberSet{{Group: "achats", Message: "a"}, {Group: "voyages", Message: "a"}}); err != nil {
		t.Fatal(err)
	}
	call := ruleCall(config, map[string]string{paramGroupName: "achats"})
	if _, err := instance.Run(context.Background(), operationGroupRemove, call); err != nil {
		t.Fatal(err)
	}
	if left := storedMembers(t, config); len(left) != 1 || left[0].Group != "voyages" {
		t.Fatalf("members = %+v, want the other group alone", left)
	}
	if _, err := instance.Run(context.Background(), operationGroupRemove, call); !errors.Is(err, ErrNoGroup) {
		t.Fatalf("second removal = %v, want ErrNoGroup", err)
	}
}

func TestLocalActionsAreNotReplayedAndRemovingTheRuleUndoesNothing(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "shop", "project:Dossier,group:achats,file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	ruleSync(t, conn, config, fake)
	if members := storedMembers(t, config); len(members) != 1 {
		t.Errorf("members = %d, want one membership although two passes ran", len(members))
	}
	if links := storedP1Links(t, config); len(links) != 2 {
		t.Errorf("links = %+v, want the project link and the drive link once each", links)
	}
	if drive.depositCount() != 1 {
		t.Errorf("deposits = %d, want one", drive.depositCount())
	}
	if _, err := instance.Run(context.Background(), operationRuleRemove, ruleCall(config, map[string]string{paramRuleName: "shop"})); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if members := storedMembers(t, config); len(members) != 1 {
		t.Errorf("members = %d after the rule is removed, want the membership kept", len(members))
	}
	if drive.depositCount() != 1 {
		t.Errorf("deposits = %d after the rule is removed, want no new deposit", drive.depositCount())
	}
	if err := setRule(instance, config, "shop", "project:Dossier,group:achats,file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if members := storedMembers(t, config); len(members) != 1 {
		t.Errorf("members = %d after the rule is set again on a seen message, want one", len(members))
	}
	if links := storedP1Links(t, config); len(links) != 2 {
		t.Errorf("links = %+v after the rule is set again, want no replayed link", links)
	}
	if drive.depositCount() != 1 {
		t.Errorf("deposits = %d after the rule is set again, want no replayed deposit", drive.depositCount())
	}
}

func TestExcludedMessageLeavesNoLocalTrace(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "shop", "project:Dossier,group:achats,file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if len(storedMembers(t, config)) != 1 || len(storedDeposits(t, config)) != 1 {
		t.Fatal("the rule should have filed the message before the exclusion")
	}
	config.Settings.Settings[settingExclude] = "bank.example,shop.example"
	ruleSync(t, conn, config, fake)
	if members := storedMembers(t, config); len(members) != 0 {
		t.Errorf("members = %+v, an excluded message leaves no membership", members)
	}
	if deposits := storedDeposits(t, config); len(deposits) != 0 {
		t.Errorf("deposits = %+v, an excluded message leaves no PDF record", deposits)
	}
	if links := storedP1Links(t, config); len(links) != 0 {
		t.Errorf("links = %+v, an excluded message leaves no link", links)
	}
	for _, id := range noticeIDs(heldNotices(t, config)) {
		if strings.Contains(id, "p1") {
			t.Errorf("notice %s still names the excluded message", id)
		}
	}
}

func TestRuleFailingOneActionAppliesTheOthersAndSaysItOnce(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "full", "project:Dossier,group:achats", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	var full mailbox.LinkSet
	for index := range mailbox.MaxLinksPerMessage {
		full = append(full, mailbox.Link{Message: "p1", Type: linkProject, Target: fmt.Sprintf("P%02d", index)})
	}
	if err := lib.SaveLinks(full); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	ruleSync(t, conn, config, fake)
	if members := storedMembers(t, config); len(members) != 1 {
		t.Errorf("members = %d, the group must be applied although the project link was refused", len(members))
	}
	count := 0
	for _, notice := range heldNotices(t, config) {
		if notice.ID == ruleActionNotice+"full" {
			count++
		}
	}
	if count != 1 {
		t.Errorf("rule action notices = %d, want the refusal said once", count)
	}
}

func TestRuleNeedsADriveToFilePDFs(t *testing.T) {
	_, instance, _, config := localMailbox(t, nil, "")
	err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"})
	if !errors.Is(err, ErrRuleNoDrive) {
		t.Errorf("rule-set = %v, want ErrRuleNoDrive", err)
	}
}

func TestGroupNamesHoldNoControlOrInvisibleCharacter(t *testing.T) {
	_, instance, _, config := localMailbox(t, nil, "")
	conditions := map[string]string{paramQuery: "Devis"}
	for _, action := range []string{"group:a\u200bb", "group:a\x01b", "group: achats", "group:", "group:" + strings.Repeat("x", mailbox.MaxGroupNameBytes+1)} {
		if err := setRule(instance, config, "groupe", action, conditions); !errors.Is(err, ErrBadRuleAction) {
			t.Errorf("rule action %q = %v, want ErrBadRuleAction", action, err)
		}
	}
}

func TestDepositsAreBoundedPerPass(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	for index := range depositFilesPerPass + 1 {
		fake.addWithFiles(fmt.Sprintf("m%d", index), "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	}
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != depositFilesPerPass {
		t.Errorf("first pass deposits = %d, want the per pass bound of %d", got, depositFilesPerPass)
	}
	ruleSync(t, conn, config, fake)
	if got := drive.depositCount(); got != depositFilesPerPass+1 {
		t.Errorf("second pass deposits = %d, want the rest of the PDFs", got)
	}
}

func TestPDFNamesOnDriveAreValidAndKeepTheExtension(t *testing.T) {
	cases := []struct{ raw, want string }{
		{raw: "facture.pdf", want: "facture.pdf"},
		{raw: "Facture.PDF", want: "Facture.pdf"},
		{raw: "a/b\\c\x01d.pdf", want: "a_b_c_d.pdf"},
		{raw: "sans-extension", want: "sans-extension.pdf"},
		{raw: "", want: "attachment.pdf"},
		{raw: "..", want: "attachment.pdf"},
		{raw: "  spaced  .pdf ", want: "spaced.pdf"},
		{raw: strings.Repeat("é", 200)},
	}
	for _, tc := range cases {
		raw, want := tc.raw, tc.want
		got := mailbox.PDFDepositName(raw)
		if want != "" && got != want {
			t.Errorf("PDFDepositName(%q) = %q, want %q", raw, got, want)
		}
		if _, err := driveapi.ParseFileName(mailbox.DepositName(got, "abcdef12")); err != nil {
			t.Errorf("PDFDepositName(%q) = %q, not a valid drive name: %v", raw, got, err)
		}
		if !strings.HasSuffix(got, ".pdf") {
			t.Errorf("PDFDepositName(%q) = %q, want a .pdf name", raw, got)
		}
	}
}

func TestErrorsCarryNoFileNameOrContent(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = errors.New("secret-facture-2026.pdf refused")
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("secret-facture-2026.pdf", pdfBytes()))
	if err := setRule(instance, config, "pdf", "file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	if err := syncErr(conn, config, fake); err != nil && strings.Contains(err.Error(), "secret-facture") {
		t.Errorf("sync error %q carries a file name", err)
	}
}

func syncErr(conn *connector.Connector, config connector.Config, fake *fakeGmail) error {
	return conn.Sync(context.Background(), config, tokenSecrets{token: fake.token})
}

func TestGroupsAndTheWeekAreBounded(t *testing.T) {
	_, instance, _, config := localMailbox(t, nil, "")
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	var set mailbox.MemberSet
	for index := range 60 {
		set = append(set, mailbox.Member{Group: "achats", Message: fmt.Sprintf("a%02d", index), From: "Shop", Subject: "Colis", Date: now.Add(-time.Duration(index+1) * time.Minute)})
	}
	for index := range 25 {
		set = append(set, mailbox.Member{Group: fmt.Sprintf("g%02d", index), Message: fmt.Sprintf("g%02d", index), Date: now.Add(-time.Hour)})
	}
	set = append(set, mailbox.Member{Group: "ancien", Message: "old", Date: now.Add(-30 * 24 * time.Hour)})
	if saveErr := lib.SaveMembers(set); saveErr != nil {
		t.Fatal(saveErr)
	}
	output, err := instance.Run(context.Background(), operationWeek, ruleCall(config, make(map[string]string)))
	if err != nil {
		t.Fatal(err)
	}
	week := decoded[weekListing](t, output.Data)
	if week.Total != 85 || len(week.Groups) != maxWeekGroups || !week.Truncated {
		t.Errorf("week total %d, groups %d, truncated %t, want 85, %d, true", week.Total, len(week.Groups), week.Truncated, maxWeekGroups)
	}
	if len(week.Groups[0].Messages) != maxWeekMessages || week.Groups[0].Total != 60 {
		t.Errorf("first group holds %d messages of %d, want %d of 60", len(week.Groups[0].Messages), week.Groups[0].Total, maxWeekMessages)
	}
	if _, runErr := instance.Run(context.Background(), operationGroup, ruleCall(config, map[string]string{paramGroupName: "absent"})); !errors.Is(runErr, ErrNoGroup) {
		t.Errorf("group absent = %v, want ErrNoGroup", runErr)
	}
	groups, err := instance.Run(context.Background(), operationGroups, ruleCall(config, make(map[string]string)))
	if err != nil {
		t.Fatal(err)
	}
	listing := decoded[groupsListing](t, groups.Data)
	if len(listing.Groups) != 27 {
		t.Errorf("groups listed = %d, want every group of the box", len(listing.Groups))
	}
}

func TestALocalActionIsNotReplayedWhenTheServerRefusesTheLabels(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "shop", "group:achats,file-pdf,label:Projets", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = true
	if err := syncErr(conn, config, fake); err == nil {
		t.Fatal("the refused labels went unreported")
	}
	if _, err := instance.Run(context.Background(), operationGroupRemove, ruleCall(config, map[string]string{paramGroupName: "achats"})); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.SaveDeposits(nil); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = false
	ruleSync(t, conn, config, fake)
	if got := fake.labelsOf("p1"); !slices.Contains(got, "Label_1") {
		t.Fatalf("labels = %v, want the refused label tried again", got)
	}
	if members := storedMembers(t, config); len(members) != 0 {
		t.Errorf("members = %+v, want the removed group left alone", members)
	}
	if got := drive.depositCount(); got != 1 {
		t.Errorf("deposits = %d, want no second deposit once its record is gone", got)
	}
}

func TestALocalActionWaitsForItsMarkToBeWritten(t *testing.T) {
	drive := newFakeDrive()
	fault := &faults{}
	fake, instance, conn, config := localMailboxOn(t, fakePeers{value: drive}, "drive", fault.files())
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "shop", "group:achats,file-pdf,label:Projets", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = true
	failed := false
	fault.fail(func(op, path string) bool {
		if failed || !onFile("write", "p1.json")(op, path) {
			return false
		}
		_, err := os.Stat(path)
		failed = err == nil
		return failed
	})
	if err := syncErr(conn, config, fake); !errors.Is(err, errInjected) {
		t.Fatalf("sync = %v, want the failed mark reported", err)
	}
	if members, got := storedMembers(t, config), drive.depositCount(); len(members) != 0 || got != 0 {
		t.Fatalf("members = %+v, deposits = %d, want no action without its mark", members, got)
	}
	if !slices.ContainsFunc(heldNotices(t, config), func(notice mailbox.Notice) bool { return notice.ID == ruleActionNoticeFor("shop").ID }) {
		t.Error("no notice names the rule")
	}
	fault.clear()
	fake.modifyRefused = false
	ruleSync(t, conn, config, fake)
	if members, got := storedMembers(t, config), drive.depositCount(); len(members) != 1 || got != 1 {
		t.Errorf("members = %+v, deposits = %d, want the actions applied once by the next pass", members, got)
	}
}

func TestALocalActionCutByAStopIsReportedAndNotReplayed(t *testing.T) {
	drive := newFakeDrive()
	fake, instance, conn, config := localMailbox(t, fakePeers{value: drive}, "drive")
	fake.addWithFiles("p1", "Shop <a@shop.example>", ruleFuture(), pdfFile("facture.pdf", pdfBytes()))
	if err := setRule(instance, config, "shop", "label:Projets", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = true
	if err := syncErr(conn, config, fake); err == nil {
		t.Fatal("the refused labels went unreported")
	}
	if err := setRule(instance, config, "shop", "group:achats,file-pdf", map[string]string{paramQuery: "Devis"}); err != nil {
		t.Fatal(err)
	}
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	message, err := lib.Get("p1")
	if err != nil {
		t.Fatal(err)
	}
	message.RulesLocal, message.RulesStarted = []string{"shop"}, []string{"shop"}
	if err = errors.Join(lib.Put(message), lib.dropIndex()); err != nil {
		t.Fatal(err)
	}
	fake.modifyRefused = false
	ruleSync(t, conn, config, fake)
	if members, got := storedMembers(t, config), drive.depositCount(); len(members) != 0 || got != 0 {
		t.Errorf("members = %+v, deposits = %d, want nothing replayed", members, got)
	}
	if !slices.ContainsFunc(heldNotices(t, config), func(notice mailbox.Notice) bool { return notice.ID == ruleActionNoticeFor("shop").ID }) {
		t.Error("the cut action raised no notice")
	}
	if message, err = lib.Get("p1"); err != nil || len(message.RulesStarted) != 0 {
		t.Errorf("started = %v, %v, want the cut reported once", message.RulesStarted, err)
	}
}

func TestAFullTrackingKeepsTheRecordOfAPDFWhoseNoticeIsUnread(t *testing.T) {
	_, _, _, config := localMailbox(t, nil, "")
	lib, err := openLibraryWith(mailRoot(config), disk.OSFiles())
	if err != nil {
		t.Fatal(err)
	}
	set := make(mailbox.DepositSet, mailbox.MaxDeposits)
	for index := range set {
		set[index] = mailbox.Deposit{Message: fmt.Sprintf("m%d", index), Part: "1", Name: "a.pdf", Stage: mailbox.DepositUnreadable}
	}
	if err := errors.Join(lib.SaveDeposits(set), lib.raiseNotice(depositNotice(mailbox.DepositUnreadable, set[0]))); err != nil {
		t.Fatal(err)
	}
	added := mailbox.Message{ID: "new", Attachments: []mailbox.Attachment{{Part: "1", Name: "b.pdf", Type: "application/pdf"}}}
	if err := queueDeposits(lib, added); err != nil {
		t.Fatal(err)
	}
	kept := storedDeposits(t, config)
	if kept.Find("m0", "1") < 0 || kept.Find("m1", "1") >= 0 || kept.Find("new", "1") < 0 {
		t.Fatal("the record behind an unread notice left, want it kept so that an exclusion erases both")
	}
}
