package mail

import (
	"testing"

	"github.com/Herrscherd/herrscher-contracts/i18n"
	"github.com/Herrscherd/herrscher-contracts/i18n/i18ntest"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func TestTheCatalogHoldsEveryKeyTheConnectorNamesInEveryLanguage(t *testing.T) {
	i18ntest.Check(t, localeRoot{})
	catalog, err := i18n.NewCatalog(nil, localeRoot{})
	if err != nil {
		t.Fatal(err)
	}
	connector := testConnector("http://unused.invalid", nil)
	keys := []string{"mail.drafts.empty", "mail.draft.attachment", "mail.draft.link", "mail.param.attach_as", "mail.check.link_access", "mail.error.link_bcc", "mail.check.none", "mail.check.no_recipient", "mail.check.empty_subject", "mail.check.attachment_missing", "mail.check.external_recipient", "mail.check.private_repository", "mail.check.unverified_repository", "mail.ls.empty", "mail.ls.truncated", "mail.labels.empty", "mail.aliases.empty", "mail.alias.primary", "mail.alias.default", "mail.alias.unverified", "mail.error.unknown_sender", "mail.error.unreadable_aliases", "mail.error.sender_unverified", "mail.read.subject", "mail.read.from", "mail.read.to", "mail.read.date", "mail.read.truncated", "mail.read.attachment", keyAlertsPending, keyAlreadyQueued, keyNoOutgoing, keyCancelTooLate, keyScheduleNotFuture, keyInOutbox, keyDraftChanged, keyUnreadableOutbox, keyNoticeLate, keyNoticeRefused, keyNoticeUncert, keyNoticeBlocked, keyNoticeUnread, keyNoticeUnbuild, keyNoticeRules, keyMessageTooLarge, keyNotUncertain, keyOutboxEmpty, keySignInExpired, keyNoMessage, keyBadExclusion, keyTooLarge, keyRemoteStatus, keyNoStateDir, keySearchParticipant, keyUnreachable, keyUnreadableAnswer, keyUnreadableMessage, keyUnknownFolder, keyNotInFolder, keyNoIDs, keyTooManyIDs, keyUnknownLabel, keyBadChoice, keyBadSnoozeDate, keySnoozeNotFuture, keySnoozesUnreadable, keyRulesUnreadable, keyRuleNotFound, keyTooManyRules, keyNoRuleAction, keyTooManyRuleActs, keyBadRuleAction, keyRuleSystemLabel, keyBadRuleName, keyRulesEmpty, keyRuleLine, keyRuleMissing, keyNoticeFollowup, keyFollowupsEmpty, keyBadFollowupDelay, keyNotSentByBox, keyFollowupsUnreadable, keyHorizonUnreadable, keyNoticesUnreadable, followStateKey(mailbox.StateWaiting), followStateKey(mailbox.StateUnanswered), followStateKey(mailbox.StateStale), keyFollowupsTruncated, keyBadDigest, keyDigestsUnreadable, keyDigestCurrent, keyDigestStale, keyDigestHead, keyThreadTruncated, keyDigestsEmpty, keyDigestsTruncated, keyNoticeCopy, keyNoticeReminder, keySMTPLogin, keySMTPNoSTARTTLS, keySMTPNoAuth, keySMTPCertificate, keySentFolder, keyAttachmentGone, keyMessageGone, keyAttachmentTooLarge, keyAttachmentUnreadable, keyNoAttachmentCompare, keyPartNeeded, keyCompareNone, keyCompareCurrent, keyComparePrevious, keyCompareSame, keyCompareDiffers, keyCompareNotRead, keyCompareTooLong, keyCompareCut}
	for _, spec := range connector.Operations() {
		keys = append(keys, spec.Help)
		for _, param := range spec.Params {
			keys = append(keys, param.Help)
		}
	}
	for _, kind := range connector.Kinds() {
		keys = append(keys, kind.Help)
		for _, setting := range kind.Settings {
			keys = append(keys, setting.Help)
		}
	}
	for _, key := range keys {
		if !catalog.Has(key) {
			t.Errorf("the catalog has no message %q", key)
		}
	}
}
