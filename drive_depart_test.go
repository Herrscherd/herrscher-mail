package mail

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Herrscherd/herrscher-contracts/connector"
	"github.com/Herrscherd/herrscher-rclone-drive/driveapi"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const fakeLinkBase = "https://drive.google.com/file/d/"

type fakeDrive struct {
	mu            sync.Mutex
	deposits      []string
	contents      map[string]string
	depositErr    error
	depositFailOn string
	shareErr      error
	grantedBefore []string
	unshares      [][]string
	unshareErr    error
	shares        int
}

func newFakeDrive() *fakeDrive {
	return &fakeDrive{contents: make(map[string]string)}
}

func (d *fakeDrive) FolderExists(context.Context, driveapi.Folder) (bool, error) {
	return true, nil
}

func (d *fakeDrive) Deposit(_ context.Context, deposit driveapi.Deposit) (driveapi.StoredFile, error) {
	data, err := io.ReadAll(deposit.Content())
	if err != nil {
		return driveapi.StoredFile{}, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.deposits = append(d.deposits, deposit.Name().String())
	if d.depositErr != nil && (d.depositFailOn == "" || strings.Contains(deposit.Name().String(), d.depositFailOn)) {
		return driveapi.StoredFile{}, d.depositErr
	}
	ref := "Herrscher/" + deposit.Name().String()
	d.contents[ref] = string(data)
	return driveapi.NewStoredFile(ref)
}

func (d *fakeDrive) Share(_ context.Context, request driveapi.ShareRequest) (driveapi.Shared, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.shares++
	file := request.File()
	if d.shareErr != nil {
		return driveapi.Shared{File: file, Grants: grantsOf(d.grantedBefore)}, d.shareErr
	}
	return driveapi.Shared{File: file, Link: fakeLinkBase + strings.ReplaceAll(file.Ref, "/", "-"), Grants: grantsOf(addressesOf(request))}, nil
}

func (d *fakeDrive) Unshare(_ context.Context, shared driveapi.Shared) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	var addresses []string
	for _, grant := range shared.Grants {
		addresses = append(addresses, grant.Address)
	}
	d.unshares = append(d.unshares, addresses)
	return d.unshareErr
}

func (d *fakeDrive) depositCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.deposits)
}

func (d *fakeDrive) unsharedAddresses() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var all []string
	for _, call := range d.unshares {
		all = append(all, call...)
	}
	return all
}

func addressesOf(request driveapi.ShareRequest) []string {
	return request.Addresses()
}

type depositOnly struct {
	drive *fakeDrive
}

func (d depositOnly) FolderExists(ctx context.Context, folder driveapi.Folder) (bool, error) {
	return d.drive.FolderExists(ctx, folder)
}

func (d depositOnly) Deposit(ctx context.Context, deposit driveapi.Deposit) (driveapi.StoredFile, error) {
	return d.drive.Deposit(ctx, deposit)
}

func driveOutbox(t *testing.T, peers connector.PeerResolver, drive string) (*connector.Instance, *connector.Connector, connector.Config, *fakeGmail) {
	t.Helper()
	fake := newFakeGmail()
	conn, config := mailboxConfigWith(t, fake, "bank.example", disk.OSFiles(), time.Now)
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
	return instance, conn, config, fake
}

func linkedMessage(t *testing.T, instance *connector.Instance, config connector.Config, recipients string, names ...string) mailbox.Draft {
	t.Helper()
	draft := createDraft(t, instance, config, map[string]string{
		paramFrom: fakeAddress, paramRecipients: recipients, paramSubject: "Dossier", paramBody: "Voici les fichiers",
	})
	for _, name := range names {
		if _, err := attachAs(t, instance, config, draft.ID, name, attachAsLink); err != nil {
			t.Fatal(err)
		}
	}
	return draft
}

func sendAndDepart(t *testing.T, instance *connector.Instance, conn *connector.Connector, config connector.Config, fake *fakeGmail, draft mailbox.Draft) {
	t.Helper()
	accept := string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: accept}); err != nil {
		t.Fatalf("send = %v", err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
}

func TestALinkedFileIsDepositedSharedAndItsLinkEntersTheSentBody(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want one", got)
	}
	sent := string(fake.sends[0])
	if !strings.Contains(sent, "rapport.pdf : "+fakeLinkBase) {
		t.Errorf("the sent body lacks the link line: %q", sent)
	}
	if strings.Contains(sent, "Content-Disposition: attachment") {
		t.Error("a linked file was also attached to the message")
	}
	if drive.depositCount() != 1 || len(drive.deposits) != 1 || !strings.HasPrefix(drive.deposits[0], "rapport-") || !strings.HasSuffix(drive.deposits[0], ".pdf") {
		t.Errorf("deposits = %v, want one file named after rapport with a suffix", drive.deposits)
	}
	if got := drive.unsharedAddresses(); len(got) != 0 {
		t.Errorf("a sent message took access back: %v", got)
	}
}

func TestARefusedDepositSendsNothingAndKeepsTheDraft(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = errors.Join(connector.ErrUnsent, errors.New("refused by the drive"))
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none after a refused deposit", got)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back: %v", err)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkRefused {
		t.Fatalf("notices = %+v, want one link refusal", notices)
	}
}

func TestADepositErrorWithoutNotSentIsAnUnknownOutcome(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = errors.New("the drive answered badly")
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkUnknown {
		t.Fatalf("notices = %+v, want one unknown-outcome notice", notices)
	}
}

func TestAStoppedDepositIsNeverReplayed(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatal(err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	record := recordOf(t, config, draft.ID)
	record.Links[0].Stage = mailbox.LinkDepositing
	record.Links[0].Deposit = "rapport-aaaaaaaa.pdf"
	if err := draftStore(instanceRoot(config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := drive.depositCount(); got != 0 {
		t.Fatalf("deposits = %d, want none for an interrupted deposit", got)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkUnknown {
		t.Fatalf("notices = %+v, want one unknown-outcome link notice", notices)
	}
}

func TestARefusedShareTakesBackTheAccessItGranted(t *testing.T) {
	drive := newFakeDrive()
	drive.shareErr = &driveapi.AddressRefusedError{Address: "carl@partner.test"}
	drive.grantedBefore = []string{"bob@partner.test"}
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "bob@partner.test, carl@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none after a refused share", got)
	}
	if got := drive.unsharedAddresses(); len(got) != 1 || got[0] != "bob@partner.test" {
		t.Fatalf("unshared = %v, want the granted address bob", got)
	}
}

func TestAFailedSecondLinkTakesBackTheFirstLinkAccess(t *testing.T) {
	drive := newFakeDrive()
	drive.depositErr = errors.New("refused by the drive")
	drive.depositFailOn = "notes"
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf", "notes.txt")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
	if got := drive.unsharedAddresses(); len(got) != 1 || got[0] != "alice@partner.test" {
		t.Fatalf("unshared = %v, want the access the first link was given", got)
	}
	if drive.depositCount() != 2 {
		t.Fatalf("deposits = %d, want two attempts in order", drive.depositCount())
	}
}

func TestADriveThatCannotShareIsRefusedBeforeAnyDeposit(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: depositOnly{drive: drive}}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := drive.depositCount(); got != 0 {
		t.Fatalf("deposits = %d, want none before the refusal", got)
	}
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back: %v", err)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkNoShare {
		t.Fatalf("notices = %+v, want one notice saying the drive cannot share", notices)
	}
}

func TestASharingUnsupportedAtShareReturnsTheDraftWithoutAccess(t *testing.T) {
	drive := newFakeDrive()
	drive.shareErr = driveapi.ErrSharingUnsupported
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	sendAndDepart(t, instance, conn, config, fake, draft)
	if got := fake.sendAttempts(); got != 0 {
		t.Fatalf("sends = %d, want none", got)
	}
	if got := drive.unsharedAddresses(); len(got) != 0 {
		t.Fatalf("unshared = %v, want nothing since no access was given", got)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkRefused {
		t.Fatalf("notices = %+v, want one refusal notice", notices)
	}
}

func TestALinkWithoutADriveSettingIsRefusedBeforeItIsQueued(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, _ := driveOutbox(t, fakePeers{value: drive}, "")
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	accept := string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)
	_, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: accept})
	if !errors.Is(err, ErrDriveUndeclared) || !errors.Is(err, connector.ErrUnsent) {
		t.Fatalf("send = %v, want ErrDriveUndeclared, unsent", err)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 0 || drive.depositCount() != 0 {
		t.Fatalf("notices = %+v, deposits = %d, want none", notices, drive.depositCount())
	}
}

func TestTheLinkRefusalNamesTheFileNotItsContent(t *testing.T) {
	failure := &linkFailureError{name: "rapport.pdf", cause: errors.Join(errSendRefused, errors.New("x"))}
	notice := linkNotice(mailbox.Outgoing{ID: "<id@example.test>", MessageID: "<m@example.test>"}, failure)
	if notice.Key != keyNoticeLinkRefused || notice.Params[paramLinkFile] != "rapport.pdf" {
		t.Fatalf("notice = %+v, want the refusal key and the file name", notice)
	}
	if strings.Contains(failure.Error(), "rapport") {
		t.Error("the error names the file")
	}
}

func TestTheLinkedFileBytesDoNotCountInTheComposedMessage(t *testing.T) {
	instance, _, config, _ := seededMailbox(t)
	draft := createDraft(t, instance, config, map[string]string{paramFrom: fakeAddress, paramRecipients: "alice@partner.test", paramSubject: "Gros", paramBody: "Voir"})
	big := strings.Repeat("x", 1<<20)
	call := draftCall(t, config, map[string]string{paramID: draft.ID, paramAttachmentName: "gros.bin", paramAs: attachAsLink})
	call.Sources = map[string]io.Reader{paramFile: strings.NewReader(big)}
	call.MaxBytes = mailbox.MaxAttachmentBytes
	if _, err := instance.Run(context.Background(), operationAttach, call); err != nil {
		t.Fatal(err)
	}
	read, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID})
	if err != nil {
		t.Fatal(err)
	}
	record := mailbox.Queue("<id@example.test>", "<mid@example.test>", decoded[mailbox.Draft](t, read.Data), time.Now(), time.Now())
	composed, err := (&outbox{store: draftStore(instanceRoot(config))}).outgoingBytes(record, time.Now(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(composed.Data) >= 1<<20 {
		t.Fatalf("composed size = %d, the linked megabyte must not be in it", len(composed.Data))
	}
}

func TestASharedLinkDoesNotNeedTheDriveToSend(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, fake := driveOutbox(t, fakePeers{err: connector.ErrPeerAbsent}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatal(err)
	}
	record := recordOf(t, config, draft.ID)
	record = record.StartDeposit(0, "rapport-abcd1234.pdf").FinishDeposit(0, "Herrscher/rapport-abcd1234.pdf").StartShare(0, []string{"alice@partner.test"}).FinishShare(0, fakeLinkBase+"x", []string{"alice@partner.test"})
	if err := draftStore(instanceRoot(config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	backdate(t, config, draft.ID, time.Now().Add(-time.Second))
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if got := fake.sendAttempts(); got != 1 {
		t.Fatalf("sends = %d, want the shared message to leave without the drive", got)
	}
	if drive.depositCount() != 0 {
		t.Fatal("a shared link was deposited again")
	}
}

func TestAStopDuringAShareReturnsTheDraftAndTakesBackTheAskedAccess(t *testing.T) {
	drive := newFakeDrive()
	instance, _, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	accept := string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: accept}); err != nil {
		t.Fatal(err)
	}
	record := recordOf(t, config, draft.ID)
	record.State = mailbox.OutgoingSending
	record = record.StartDeposit(0, "rapport-abcd1234.pdf").FinishDeposit(0, "ref-1").StartShare(0, []string{"alice@partner.test"})
	if err := draftStore(instanceRoot(config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	name, err := parseDrive(testDrive)
	if err != nil {
		t.Fatal(err)
	}
	box := &account{root: instanceRoot(config), guards: newGuardTable(0), files: disk.OSFiles(), drive: name, peers: fakePeers{value: drive}}
	if err := box.outbox().departOne(t.Context(), draft.ID); err != nil {
		t.Fatal(err)
	}
	if got := drive.unsharedAddresses(); !containsAll(got, "alice@partner.test") {
		t.Fatalf("unshared = %v, want the asked address in the same pass", got)
	}
	if _, err := draftStore(instanceRoot(config)).Outgoing(draft.ID); !errors.Is(err, mailbox.ErrAbsent) && !errors.Is(err, ErrNoOutgoing) {
		t.Fatalf("outbox = %v, want the message back in the drafts in the same pass", err)
	}
	if fake.sendAttempts() != 0 || drive.shares != 0 || drive.depositCount() != 0 {
		t.Fatal("a stopped share was replayed or its message sent")
	}
}

func TestAStaleSendingDepositIsReturnedNotUncertain(t *testing.T) {
	drive := newFakeDrive()
	instance, conn, config, fake := driveOutbox(t, fakePeers{value: drive}, testDrive)
	draft := linkedMessage(t, instance, config, "alice@partner.test", "rapport.pdf")
	if _, err := runDraftOp(t, instance, config, operationSend, map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertLinkAccess) + "," + string(mailbox.AlertExternalRecipient)}); err != nil {
		t.Fatal(err)
	}
	record := recordOf(t, config, draft.ID)
	record.State = mailbox.OutgoingSending
	record = record.StartDeposit(0, "rapport-abcd1234.pdf")
	if err := draftStore(instanceRoot(config)).SaveOutgoing(record); err != nil {
		t.Fatal(err)
	}
	if err := syncOnce(conn, config, fake); err != nil {
		t.Fatal(err)
	}
	if _, err := draftStore(instanceRoot(config)).Outgoing(draft.ID); err == nil {
		t.Fatal("a stale message stopped before its share stayed in the outbox")
	}
	if _, err := runDraftOp(t, instance, config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not back: %v", err)
	}
	if notices := pendingNotices(t, conn, config); len(notices) != 1 || notices[0].Key != keyNoticeLinkUnknown {
		t.Fatalf("notices = %+v, want the unknown drive outcome notice", notices)
	}
	if fake.sendAttempts() != 0 {
		t.Fatal("a stale message stopped before its share was sent")
	}
}
