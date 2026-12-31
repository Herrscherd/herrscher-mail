package mail

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	contracts "github.com/Herrscherd/herrscher-contracts"
	"github.com/Herrscherd/herrscher-contracts/connector"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

const (
	smtpFrom    = fakeIMAPUser
	smtpAlias   = "contact@example.test"
	smtpFriend  = "alice@partner.test"
	smtpBlind   = "audit@partner.test"
	smtpSubject = "Bonjour"
	smtpBody    = "Corps du message"
)

type smtpBox struct {
	t        *testing.T
	imap     *fakeIMAP
	smtp     *fakeSMTP
	sent     *fakeIMAPFolder
	conn     *connector.Connector
	config   connector.Config
	instance *connector.Instance
}

func newSMTPBox(t *testing.T) *smtpBox {
	t.Helper()
	return newSMTPBoxWith(t, nil, nil)
}

func newSMTPBoxWith(t *testing.T, extra map[string]string, peers connector.PeerResolver) *smtpBox {
	t.Helper()
	imapFake := newFakeIMAP(t, true, false)
	imapFake.addFolder("INBOX", `\HasNoChildren`)
	sent := imapFake.addFolder("Sent", `\HasNoChildren \Sent`)
	smtpFake := newFakeSMTP(t)
	settings := map[string]string{
		settingFingerprint:  imapFake.leaf,
		settingAliases:      smtpAlias,
		settingSMTPHost:     "127.0.0.1",
		settingSMTPPort:     smtpFake.port(),
		settingSMTPSecurity: securityTLS,
		settingSMTPPin:      smtpFake.leaf,
	}
	maps.Copy(settings, extra)
	config := imapConfig(t, imapFake, securityTLS, settings)
	config.Peers = peers
	if err := os.MkdirAll(instanceRoot(config), 0o700); err != nil {
		t.Fatal(err)
	}
	conn := newConnectorWith(disk.OSFiles(), time.Now, http.DefaultClient, http.DefaultClient, "", time.Millisecond, 0)
	box := &smtpBox{t: t, imap: imapFake, smtp: smtpFake, sent: sent, conn: conn, config: config}
	if err := box.sync(); err != nil {
		t.Fatalf("first sync = %v", err)
	}
	instance, err := conn.Build(t.Context(), config, box.secrets())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	box.instance = instance
	return box
}

func (b *smtpBox) secrets() imapSecrets {
	return imapSecrets{password: fakeIMAPPassword}
}

func (b *smtpBox) sync() error {
	return b.syncWith(b.config)
}

func (b *smtpBox) syncWith(config connector.Config) error {
	return b.conn.Sync(b.t.Context(), config, b.secrets())
}

func (b *smtpBox) notices() []connector.OperatorNotice {
	b.t.Helper()
	notices, err := b.conn.Notify(b.t.Context(), b.config, b.secrets())
	if err != nil {
		b.t.Fatal(err)
	}
	return notices
}

func (b *smtpBox) draft(extra map[string]string) mailbox.Draft {
	b.t.Helper()
	fields := map[string]string{paramFrom: smtpFrom, paramRecipients: smtpFriend, paramSubject: smtpSubject, paramBody: smtpBody}
	maps.Copy(fields, extra)
	return createDraft(b.t, b.instance, b.config, fields)
}

func (b *smtpBox) queue(extra map[string]string) mailbox.Draft {
	b.t.Helper()
	draft := b.draft(extra)
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(b.t, b.instance, b.config, operationSend, values); err != nil {
		b.t.Fatalf("send = %v", err)
	}
	return draft
}

func (b *smtpBox) departNow(identifier string) error {
	b.t.Helper()
	backdate(b.t, b.config, identifier, time.Now().Add(-time.Minute))
	return b.sync()
}

func (b *smtpBox) excluding(domain string) connector.Config {
	settings := maps.Clone(b.config.Settings.Settings)
	settings[settingExclude] = domain
	config := b.config
	config.Settings = contracts.PluginConfig{Settings: settings}
	return config
}

func (b *smtpBox) sentCopies() []string {
	b.imap.mu.Lock()
	defer b.imap.mu.Unlock()
	var copies []string
	for _, message := range b.sent.messages {
		copies = append(copies, message.raw)
	}
	return copies
}

func noticesWithKey(notices []connector.OperatorNotice, key string) int {
	count := 0
	for _, notice := range notices {
		if notice.Key == key {
			count++
		}
	}
	return count
}

func TestASendHidesBccFromTheServerHeadersAndKeepsOneCopyInSent(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.queue(map[string]string{paramBcc: smtpBlind})
	if err := box.departNow(draft.ID); err != nil {
		t.Fatalf("departure = %v", err)
	}
	deliveries := box.smtp.sentDeliveries()
	if len(deliveries) != 1 {
		t.Fatalf("deliveries = %d, want one", len(deliveries))
	}
	if !slices.Contains(deliveries[0].recipients, smtpBlind) || !slices.Contains(deliveries[0].recipients, smtpFriend) {
		t.Fatalf("envelope recipients = %v, want the recipient and the Bcc address", deliveries[0].recipients)
	}
	if strings.Contains(deliveries[0].data, smtpBlind) || strings.Contains(strings.ToLower(deliveries[0].data), "\r\nbcc:") {
		t.Fatalf("transmitted headers carry the Bcc address:\n%s", deliveries[0].data)
	}
	copies := box.sentCopies()
	if len(copies) != 1 {
		t.Fatalf("copies in Sent = %d, want one", len(copies))
	}
	if strings.Contains(copies[0], smtpBlind) || strings.Contains(strings.ToLower(copies[0]), "\r\nbcc:") {
		t.Fatalf("the copy in Sent keeps the Bcc:\n%s", copies[0])
	}
}

func TestASendFromTheAliasUsesItAsEnvelopeSender(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.queue(map[string]string{paramFrom: smtpAlias})
	if err := box.departNow(draft.ID); err != nil {
		t.Fatalf("departure = %v", err)
	}
	deliveries := box.smtp.sentDeliveries()
	if len(deliveries) != 1 || deliveries[0].from != smtpAlias {
		t.Fatalf("deliveries = %+v, want one with the alias as MAIL FROM", deliveries)
	}
}

func TestAnUncertainCutAfterTheDataEndIsNeverSentAgain(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.cutAfterData = true })
	draft := box.queue(nil)
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		backdate(t, box.config, draft.ID, time.Now().Add(-time.Minute))
		if err := box.sync(); err != nil {
			t.Fatal(err)
		}
	}
	if dataEnds := box.smtp.counts().dataEnds; dataEnds != 1 {
		t.Fatalf("message bodies ended on the server = %d, want exactly one", dataEnds)
	}
	if got := noticesWithKey(box.notices(), keyNoticeUncert); got != 1 {
		t.Fatalf("uncertain notices = %d, want one", got)
	}
}

func TestARefusedRecipientSendsNoBodyAndReturnsTheDraft(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.refuseRecipient = smtpFriend })
	draft := box.queue(nil)
	if err := box.departNow(draft.ID); err != nil {
		t.Fatalf("departure = %v", err)
	}
	if dataEnds := box.smtp.counts().dataEnds; dataEnds != 0 {
		t.Fatalf("message bodies sent after a refused recipient = %d, want none", dataEnds)
	}
	if got := noticesWithKey(box.notices(), keyNoticeRefused); got != 1 {
		t.Fatalf("refused notices = %d, want one", got)
	}
	if _, err := runDraftOp(t, box.instance, box.config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the returned draft cannot be read = %v", err)
	}
}

func TestACancelBeforeTheDelayOpensNoSMTPConnection(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.queue(nil)
	if _, err := runDraftOp(t, box.instance, box.config, operationCancel, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("cancel = %v", err)
	}
	if err := box.sync(); err != nil {
		t.Fatalf("sync = %v", err)
	}
	if connections := box.smtp.counts().connections; connections != 0 {
		t.Fatalf("SMTP connections after a cancel = %d, want none", connections)
	}
	if deliveries := box.smtp.sentDeliveries(); len(deliveries) != 0 {
		t.Fatalf("deliveries after a cancel = %+v, want none", deliveries)
	}
}

func TestAScheduledSendLeavesOnlyWhenItsTimeHasCome(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.draft(nil)
	until := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	values := map[string]string{paramID: draft.ID, paramUntil: until, paramAccept: string(mailbox.AlertExternalRecipient)}
	if _, err := runDraftOp(t, box.instance, box.config, operationSchedule, values); err != nil {
		t.Fatalf("schedule = %v", err)
	}
	if err := box.sync(); err != nil {
		t.Fatalf("sync before the time = %v", err)
	}
	if connections := box.smtp.counts().connections; connections != 0 {
		t.Fatalf("SMTP connections before the scheduled time = %d, want none", connections)
	}
	if err := box.departNow(draft.ID); err != nil {
		t.Fatalf("departure = %v", err)
	}
	if deliveries := box.smtp.sentDeliveries(); len(deliveries) != 1 {
		t.Fatalf("deliveries after the scheduled time = %d, want one", len(deliveries))
	}
}

func TestAnExcludedRecipientIsBlockedAtDepartureWithoutDelivery(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.queue(nil)
	backdate(t, box.config, draft.ID, time.Now().Add(-time.Minute))
	if err := box.syncWith(box.excluding("partner.test")); err != nil {
		t.Fatalf("sync = %v", err)
	}
	if connections := box.smtp.counts().connections; connections != 0 {
		t.Fatalf("SMTP connections for an excluded recipient = %d, want none", connections)
	}
	if deliveries := box.smtp.sentDeliveries(); len(deliveries) != 0 {
		t.Fatalf("deliveries of an excluded recipient = %+v, want none", deliveries)
	}
	if got := noticesWithKey(box.notices(), keyNoticeBlocked); got != 1 {
		t.Fatalf("blocked notices = %d, want one", got)
	}
}

func TestThePasswordIsAbsentFromErrorsNoticesAndWrittenFiles(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.rejectLogin = true })
	draft := box.queue(nil)
	departErr := box.departNow(draft.ID)
	if connections := box.smtp.counts().connections; connections == 0 {
		t.Fatal("no SMTP connection was opened, so the login path was not exercised")
	}
	rendered := fmt.Sprintf("%v %+v", departErr, box.notices())
	if strings.Contains(rendered, fakeIMAPPassword) {
		t.Fatalf("the password appears in an error or a notice: %s", rendered)
	}
	err := filepath.WalkDir(box.config.Dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		content, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if bytes.Contains(content, []byte(fakeIMAPPassword)) {
			t.Errorf("the password is written in %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAnIMAPMailboxWithSMTPOpensNoSMTPConnectionOutsideSend(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.draft(nil)
	for _, spec := range box.conn.Operations() {
		if spec.Effect == contracts.EffectSend {
			continue
		}
		_, err := runDraftOp(t, box.instance, box.config, spec.Name, map[string]string{paramID: draft.ID})
		t.Logf("%s: %v", spec.Name, err)
	}
	for range 2 {
		if err := box.sync(); err != nil {
			t.Fatalf("sync = %v", err)
		}
	}
	if connections := box.smtp.counts().connections; connections != 0 {
		t.Fatalf("SMTP connections without a send = %d, want none", connections)
	}
}

func TestAnOversizedMessageIsRefusedBeforeAnyConnection(t *testing.T) {
	box := newSMTPBox(t)
	draft := box.draft(nil)
	if _, err := attachTo(t, box.instance, box.config, draft.ID, "large.bin", bytes.NewReader(make([]byte, 20<<20))); err != nil {
		t.Fatalf("attach = %v", err)
	}
	values := map[string]string{paramID: draft.ID, paramAccept: string(mailbox.AlertExternalRecipient)}
	_, err := runDraftOp(t, box.instance, box.config, operationSend, values)
	if !errors.Is(err, ErrSMTPTooLarge) {
		t.Fatalf("send = %v, want ErrSMTPTooLarge", err)
	}
	if connections := box.smtp.counts().connections; connections != 0 {
		t.Fatalf("SMTP connections for an oversized message = %d, want none", connections)
	}
	if _, err := runDraftOp(t, box.instance, box.config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the draft is not intact after the refusal = %v", err)
	}
}

func TestAnAnswerAfterTheDataThatIsNotFinalIsUncertainAndNeverSentAgain(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.dataAnswer = "354 send more" })
	draft := box.queue(nil)
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		backdate(t, box.config, draft.ID, time.Now().Add(-time.Minute))
		if err := box.sync(); err != nil {
			t.Fatal(err)
		}
	}
	if dataEnds := box.smtp.counts().dataEnds; dataEnds != 1 {
		t.Fatalf("message bodies ended on the server = %d, want exactly one", dataEnds)
	}
	if got := noticesWithKey(box.notices(), keyNoticeUncert); got != 1 {
		t.Fatalf("uncertain notices = %d, want one", got)
	}
}

func TestATemporaryAnswerAfterTheDataIsRetriedWithoutAnyNotice(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.dataAnswer = "451 try later" })
	draft := box.queue(nil)
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	backdate(t, box.config, draft.ID, time.Now().Add(-time.Minute))
	if err := box.sync(); err != nil {
		t.Fatal(err)
	}
	if dataEnds := box.smtp.counts().dataEnds; dataEnds < 2 {
		t.Fatalf("message bodies ended on the server = %d, want a retry", dataEnds)
	}
	notices := box.notices()
	if got := noticesWithKey(notices, keyNoticeUncert) + noticesWithKey(notices, keyNoticeRefused); got != 0 {
		t.Fatalf("uncertain or refused notices after a temporary answer = %d, want none", got)
	}
}

func TestAPermanentAnswerAfterTheDataReturnsTheDraftWithANotice(t *testing.T) {
	box := newSMTPBox(t)
	box.smtp.behave(func(behaviour *smtpBehaviour) { behaviour.dataAnswer = "554 rejected" })
	draft := box.queue(nil)
	if err := box.departNow(draft.ID); err != nil {
		t.Fatal(err)
	}
	if dataEnds := box.smtp.counts().dataEnds; dataEnds != 1 {
		t.Fatalf("message bodies ended on the server = %d, want exactly one", dataEnds)
	}
	if got := noticesWithKey(box.notices(), keyNoticeRefused); got != 1 {
		t.Fatalf("refused notices = %d, want one", got)
	}
	if _, err := runDraftOp(t, box.instance, box.config, operationDraftRead, map[string]string{paramID: draft.ID}); err != nil {
		t.Fatalf("the returned draft cannot be read = %v", err)
	}
}
