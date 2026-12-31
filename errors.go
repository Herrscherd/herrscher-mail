package mail

import (
	"fmt"
	"strconv"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type returnPendingError struct {
	cause error
}

func (e returnPendingError) Error() string {
	return "the message will not leave: its draft returns at the next pass: " + e.cause.Error()
}

func (e returnPendingError) MessageKey() string {
	return keyReturnPending
}

func (e returnPendingError) MessageParams() map[string]any {
	return nil
}

func (e returnPendingError) Unwrap() error {
	return e.cause
}

type messageError struct {
	text   string
	key    string
	params map[string]any
}

func (e *messageError) Error() string {
	return e.text
}

func (e *messageError) MessageKey() string {
	return e.key
}

func (e *messageError) MessageParams() map[string]any {
	return e.params
}

const (
	keySignInExpired        = "mail.error.sign_in_expired"
	keyNoMessage            = "mail.error.no_message"
	keyBadExclusion         = "mail.error.bad_exclusion"
	keyTooLarge             = "mail.error.response_too_large"
	keyRemoteStatus         = "mail.error.remote_status"
	keyNoStateDir           = "mail.error.no_state_dir"
	keySearchParticipant    = "mail.error.search_participant"
	keyUnreachable          = "mail.error.unreachable"
	keyUnreadableAnswer     = "mail.error.unreadable_answer"
	keyUnreadableMessage    = "mail.error.unreadable_message"
	keyUnknownFolder        = "mail.error.unknown_folder"
	keyNotInFolder          = "mail.error.not_in_folder"
	keyNoIDs                = "mail.error.no_ids"
	keyTooManyIDs           = "mail.error.too_many_ids"
	keyUnknownLabel         = "mail.error.unknown_label"
	keyBadChoice            = "mail.error.bad_choice"
	keyEmptySearch          = "mail.error.empty_search"
	keyBadSnoozeDate        = "mail.error.bad_snooze_date"
	keySnoozeNotFuture      = "mail.error.snooze_not_future"
	keySnoozesUnreadable    = "mail.error.snoozes_unreadable"
	keyAlertsPending        = "mail.error.alerts_pending"
	keyAlreadyQueued        = "mail.error.already_queued"
	keyNoOutgoing           = "mail.error.no_outgoing"
	keyCancelTooLate        = "mail.error.cancel_too_late"
	keyNotUncertain         = "mail.error.not_uncertain"
	keyOutboxEmpty          = "mail.outbox.empty"
	keyScheduleNotFuture    = "mail.error.schedule_not_future"
	keyInOutbox             = "mail.error.in_outbox"
	keyDraftChanged         = "mail.error.draft_changed"
	keyUnreadableOutbox     = "mail.error.unreadable_outbox"
	keyNoDraft              = "mail.error.no_draft"
	keyCalendarUndeclared   = "mail.error.calendar_undeclared"
	keyCalendarAbsent       = "mail.error.calendar_absent"
	keyCalendarNotOffered   = "mail.error.calendar_not_offered"
	keyCalendarNotPermitted = "mail.error.calendar_not_permitted"
	keyCalendarAccess       = "mail.error.calendar_access"
	keyCalendarUnavailable  = "mail.error.calendar_unavailable"
	keyOccupationsCapped    = "mail.error.occupations_capped"
	keySlotWindowLong       = "mail.error.slot_window_long"
	keyBadCalendar          = "mail.error.bad_calendar"
	keyBadDrive             = "mail.error.bad_drive"
	keyLinkBcc              = "mail.error.link_bcc"
	keyDriveUndeclared      = "mail.error.drive_undeclared"
	keyDriveAbsent          = "mail.error.drive_absent"
	keyDriveNotOffered      = "mail.error.drive_not_offered"
	keyDriveNotPermitted    = "mail.error.drive_not_permitted"
	keyDriveAccess          = "mail.error.drive_access"
	keyDriveUnavailable     = "mail.error.drive_unavailable"
	keyDriveNoSharing       = "mail.error.drive_no_sharing"
	keyUnreadableDraft      = "mail.error.unreadable_draft"
	keyBadAddress           = "mail.error.bad_address"
	keyHeaderBreak          = "mail.error.header_break"
	keyFieldTooLarge        = "mail.error.field_too_large"
	keyBodyTooLarge         = "mail.error.body_too_large"
	keyTooManyAttachs       = "mail.error.too_many_attachments"
	keyBadAttachName        = "mail.error.bad_attachment_name"
	keyNoAttachment         = "mail.error.no_attachment"
	keyExcludedAddress      = "mail.error.excluded_address"
	keyUnknownSender        = "mail.error.unknown_sender"
	keyUnreadableAliases    = "mail.error.unreadable_aliases"
	keySenderUnverified     = "mail.error.sender_unverified"
	keyBadReference         = "mail.error.bad_reference"
	keyCopyRecipients       = "mail.error.copy_recipients"
	keyAllNeedsReply        = "mail.error.all_needs_reply"
	keyRulesUnreadable      = "mail.error.rules_unreadable"
	keyHorizonUnreadable    = "mail.error.horizon_unreadable"
	keyNoticesUnreadable    = "mail.error.notices_unreadable"
	keyRuleNotFound         = "mail.error.rule_not_found"
	keyTooManyRules         = "mail.error.too_many_rules"
	keyNoRuleAction         = "mail.error.no_rule_action"
	keyTooManyRuleActs      = "mail.error.too_many_rule_actions"
	keyBadRuleAction        = "mail.error.bad_rule_action"
	keyRuleSystemLabel      = "mail.error.rule_system_label"
	keyBadRuleName          = "mail.error.bad_rule_name"
	keyReturnPending        = "mail.error.return_pending"
	keyAttachmentGone       = "mail.error.attachment_gone"
	keyMessageGone          = "mail.error.message_gone"
	keyAttachmentTooLarge   = "mail.error.attachment_too_large"
	keyAttachmentUnreadable = "mail.error.attachment_unreadable"
	keyNoAttachmentCompare  = "mail.error.no_attachment_compare"
	keyPartNeeded           = "mail.error.part_needed"
)

const bytesPerMiB = 1 << 20

var (
	// ErrSignInExpired reports an account whose access Gmail refused: the operator signs in again.
	ErrSignInExpired = &messageError{text: "the Gmail sign in of this mailbox expired: sign in again", key: keySignInExpired}
	// ErrResponseTooLarge reports a Gmail answer above the size the connector reads.
	ErrResponseTooLarge = &messageError{text: "the answer of Gmail is larger than the connector reads", key: keyTooLarge}
	// ErrNoMessage reports a message the mailbox does not hold, or holds behind an excluded domain.
	ErrNoMessage = &messageError{text: "no such message in this mailbox", key: keyNoMessage}
	// ErrBadExclusion reports an excluded domain that is not a dotted domain name.
	ErrBadExclusion = &messageError{text: "an excluded domain is a dotted domain name, such as bank.example", key: keyBadExclusion}
	// ErrNoStateDir reports a connector given no directory to keep its mail in.
	ErrNoStateDir = &messageError{text: "the mail connector was given no state directory", key: keyNoStateDir}
	// ErrSearchParticipant reports a mail search naming a participant that is not an address.
	ErrSearchParticipant = &messageError{text: "a mail search names each participant by an email address", key: keySearchParticipant}
	// ErrUnreachable reports a Gmail call that got no answer. It never carries the address, the query or the subject.
	ErrUnreachable      = &messageError{text: "Gmail could not be reached: try again later", key: keyUnreachable}
	errUnreadableAnswer = &messageError{text: "the answer of Gmail is not readable", key: keyUnreadableAnswer}
	// ErrUnknownFolder reports a folder that is neither a system folder nor a label of the mailbox.
	ErrUnknownFolder = &messageError{text: "no such folder in this mailbox", key: keyUnknownFolder}
	// ErrNotInFolder reports a message that is not in the folder the call names.
	ErrNotInFolder = &messageError{text: "the message is not in the folder of the call", key: keyNotInFolder}
	// ErrNoIDs reports a write that names no message.
	ErrNoIDs = &messageError{text: "name at least one message identifier", key: keyNoIDs}
	// ErrTooManyIDs reports a write naming more messages than one call may change.
	ErrTooManyIDs = &messageError{text: "one call changes at most 100 messages", key: keyTooManyIDs}
	// ErrUnknownLabel reports a label the mailbox does not hold.
	ErrUnknownLabel = &messageError{text: "no such label in this mailbox", key: keyUnknownLabel}
	// ErrBadChoice reports a value outside the choices of its parameter.
	ErrBadChoice = &messageError{text: "the value is not one of the choices of the parameter", key: keyBadChoice}
	// ErrEmptySearch reports a search with neither a word nor a filter.
	ErrEmptySearch = &messageError{text: "a search needs a word or a filter", key: keyEmptySearch}
	// ErrBadSnoozeDate reports a snooze date that is not an RFC 3339 instant.
	ErrBadSnoozeDate = &messageError{text: "the snooze date is an RFC 3339 instant, such as 2027-01-15T09:00:00Z", key: keyBadSnoozeDate}
	// ErrSnoozeNotFuture reports a snooze date that is not after now.
	ErrSnoozeNotFuture = &messageError{text: "the snooze date is not in the future", key: keySnoozeNotFuture}
	// ErrSnoozesUnreadable reports a file of waiting messages that cannot be read: it is never replaced by an empty one.
	ErrSnoozesUnreadable = &messageError{text: "the file of snoozed messages cannot be read: it is kept as it is", key: keySnoozesUnreadable}
	// ErrNoDraft reports a draft the mailbox does not hold, or holds behind an excluded domain.
	ErrNoDraft = &messageError{text: "no such draft in this mailbox", key: keyNoDraft}
	// ErrCalendarUndeclared reports a slots call on a mailbox whose settings name no calendar.
	ErrCalendarUndeclared = &messageError{text: "no calendar is set: set the calendar setting to a calendar connector", key: keyCalendarUndeclared}
	// ErrCalendarAbsent reports a calendar named in the settings that is not present in the host.
	ErrCalendarAbsent = &messageError{text: "the calendar connector named in the settings is absent", key: keyCalendarAbsent}
	// ErrCalendarNotOffered reports a calendar connector that does not offer free slots.
	ErrCalendarNotOffered = &messageError{text: "the calendar connector named in the settings does not offer free slots", key: keyCalendarNotOffered}
	// ErrCalendarNotPermitted reports a calendar connector that does not allow this mailbox to read its free slots.
	ErrCalendarNotPermitted = &messageError{text: "the calendar connector does not allow this mailbox to read its free slots: grant it that permission", key: keyCalendarNotPermitted}
	// ErrCalendarAccess reports a calendar account that refuses its calendars: sign in again or restore the rights.
	ErrCalendarAccess = &messageError{text: "the calendar account refuses to have its calendars read: sign in again or restore its rights", key: keyCalendarAccess}
	// ErrCalendarUnavailable reports a calendar that cannot be read for now: the same call may succeed later.
	ErrCalendarUnavailable = &messageError{text: "the calendar cannot be read for now, try again later", key: keyCalendarUnavailable}
	// ErrOccupationsCapped reports an agenda that stopped listing occupations before the end of the window, so no slot can be trusted.
	ErrOccupationsCapped = &messageError{text: "the agenda lists too many occupations in this window to find free slots", key: keyOccupationsCapped}
	// ErrSlotWindowLong reports a window longer than the calendar can search at once.
	ErrSlotWindowLong = &messageError{text: "the window of a slot search is longer than " + strconv.Itoa(slotWindowDays) + " days", key: keySlotWindowLong, params: map[string]any{textDays: slotWindowDays}}
	// ErrBadCalendar reports a calendar setting that is not a connector name.
	ErrBadCalendar = &messageError{text: "the calendar setting is not a connector name", key: keyBadCalendar}
	// ErrBadDrive reports a drive setting that is not a connector name.
	ErrBadDrive = &messageError{text: "the drive setting is not a connector name", key: keyBadDrive}
	// ErrDriveUndeclared reports a link sent without a drive named in the drive setting.
	ErrDriveUndeclared = &messageError{text: "no drive is set: set the drive setting to a drive connector", key: keyDriveUndeclared}
	// ErrDriveAbsent reports a drive named in the settings that is not present in the host.
	ErrDriveAbsent = &messageError{text: "the drive connector named in the settings is absent", key: keyDriveAbsent}
	// ErrDriveNotOffered reports a drive connector that does not offer a folder to its peers.
	ErrDriveNotOffered = &messageError{text: "the drive connector named in the settings does not offer a folder to its peers", key: keyDriveNotOffered}
	// ErrDriveNotPermitted reports a drive connector that does not allow this mailbox to deposit files.
	ErrDriveNotPermitted = &messageError{text: "the drive connector does not allow this mailbox to deposit files: grant it that permission", key: keyDriveNotPermitted}
	// ErrDriveAccess reports a drive account that refuses to have files deposited.
	ErrDriveAccess = &messageError{text: "the drive account refuses to have files deposited: sign in again or restore its rights", key: keyDriveAccess}
	// ErrDriveUnavailable reports a drive that cannot be used for now.
	ErrDriveUnavailable = &messageError{text: "the drive cannot be used for now, try again later", key: keyDriveUnavailable}
	// ErrDriveNoSharing reports a drive that cannot give read access to named addresses, so a link is refused before any deposit.
	ErrDriveNoSharing = &messageError{text: "the drive cannot share with named addresses, so the file is not sent as a link", key: keyDriveNoSharing}
	// ErrLinkBcc reports a draft that sends a file as a link while it has a recipient in copy hidden: the link would reveal that recipient.
	ErrLinkBcc = &messageError{text: "a draft with a link cannot have a recipient in copy hidden", key: keyLinkBcc}
	// ErrUnreadableDraft reports a stored draft that cannot be read: it is kept as it is, never replaced nor removed.
	ErrUnreadableDraft = &messageError{text: "the stored draft cannot be read: it is kept as it is", key: keyUnreadableDraft}
	// ErrBadAddress reports a recipient or sender that net/mail does not parse as an address.
	ErrBadAddress = &messageError{text: "an address of the draft is not a valid mail address", key: keyBadAddress}
	// ErrHeaderBreak reports a header value holding a control character, which would inject a header.
	ErrHeaderBreak = &messageError{text: "a control character is not allowed in an address, a subject or a file name", key: keyHeaderBreak}
	// ErrFieldTooLarge reports a field of the draft longer than the connector keeps.
	ErrFieldTooLarge = &messageError{text: "a field of the draft is longer than the connector keeps", key: keyFieldTooLarge}
	// ErrBadReference reports a message reference that is not an identifier between angle brackets.
	ErrBadReference = &messageError{text: "a message reference of the draft is not an identifier between angle brackets, without blank or control character", key: keyBadReference}
	// ErrCopyRecipients reports a reply copying recipients that the stored message cut: they must be named again.
	ErrCopyRecipients = &messageError{text: "the recipients of this message cannot be copied whole: name them with to and cc", key: keyCopyRecipients}
	// ErrAllNeedsReply reports an all option given without a reply, which has no message to copy recipients from.
	ErrAllNeedsReply = &messageError{text: "all copies the recipients of a message: it needs reply", key: keyAllNeedsReply}
	// ErrRulesUnreadable reports a file of rules that cannot be read: it is kept as it is, and no rule applies.
	ErrRulesUnreadable = &messageError{text: "the file of rules cannot be read: it is kept as it is, and no rule applies", key: keyRulesUnreadable}
	// ErrHorizonUnreadable reports a date of eviction that cannot be read: nothing is evicted and no rule applies.
	ErrHorizonUnreadable = &messageError{text: "the date of the last eviction cannot be read: its file is kept as it is, nothing is evicted and no rule applies", key: keyHorizonUnreadable}
	// ErrNoticesUnreadable reports a file of notices that cannot be read: it is kept as it is.
	ErrNoticesUnreadable = &messageError{text: "the file of notices cannot be read: it is kept as it is", key: keyNoticesUnreadable}
	// ErrRuleNotFound reports a rule name the mailbox does not hold.
	ErrRuleNotFound = &messageError{text: "no such rule in this mailbox", key: keyRuleNotFound}
	// ErrTooManyRules reports a new rule once the mailbox holds the most rules it may.
	ErrTooManyRules = &messageError{text: "a mailbox holds at most 50 rules", key: keyTooManyRules}
	// ErrNoRuleAction reports a rule given no action.
	ErrNoRuleAction = &messageError{text: "a rule needs at least one action", key: keyNoRuleAction}
	// ErrTooManyRuleActions reports a rule given more actions than it may hold.
	ErrTooManyRuleActions = &messageError{text: "a rule holds at most 5 actions", key: keyTooManyRuleActs}
	// ErrBadRuleAction reports an action that is not one of the actions of a rule.
	ErrBadRuleAction = &messageError{text: "a rule action is star, unstar, read, unread, archive, trash, label:NAME, unlabel:NAME, project:NAME, group:NAME or file-pdf", key: keyBadRuleAction}
	// ErrRuleSystemLabel reports a rule label that is a system label: archive, trash and spam are rule actions of their own.
	ErrRuleSystemLabel = &messageError{text: "a rule acts on your own labels only, archive and trash are the rule actions for moving a message", key: keyRuleSystemLabel}
	// ErrBadRuleName reports a rule name that is not a lowercase word of letters, digits, hyphens or underscores.
	ErrBadRuleName = &messageError{text: "a rule name is 1 to 64 lowercase letters, digits, hyphens or underscores, starting with a letter or a digit", key: keyBadRuleName}
	// ErrBodyTooLarge reports a draft body longer than the connector keeps.
	ErrBodyTooLarge = &messageError{text: "the body of the draft is longer than the connector keeps", key: keyBodyTooLarge}
	// ErrTooManyAttachments reports a draft that already holds the most attachments it may.
	ErrTooManyAttachments = &messageError{text: "a draft holds at most 20 attachments", key: keyTooManyAttachs}
	// ErrBadAttachmentName reports an attachment name that is empty, a path, hidden or holds a control character.
	ErrBadAttachmentName = &messageError{text: "an attachment name is a plain file name, without a path or a leading dot", key: keyBadAttachName}
	// ErrNoAttachment reports an attachment the draft does not hold.
	ErrNoAttachment = &messageError{text: "no such attachment in this draft", key: keyNoAttachment}
	// ErrAttachmentGone reports an attachment the server no longer holds, so nothing is compared.
	ErrAttachmentGone = &messageError{text: "the attachment is no longer on the server: nothing was compared", key: keyAttachmentGone}
	// ErrMessageGone reports a message the server no longer holds, so nothing is compared.
	ErrMessageGone = &messageError{text: "the message is no longer on the server: nothing was compared", key: keyMessageGone}
	// ErrAttachmentTooLarge refuses an attachment above the size the comparison reads.
	ErrAttachmentTooLarge = &messageError{
		text:   fmt.Sprintf("the attachment is above %d MiB: nothing was compared", mailbox.MaxAttachmentBytes/bytesPerMiB),
		key:    keyAttachmentTooLarge,
		params: map[string]any{"MiB": mailbox.MaxAttachmentBytes / bytesPerMiB},
	}
	// ErrAttachmentUnreadable reports an attachment whose transfer encoding cannot be decoded.
	ErrAttachmentUnreadable = &messageError{text: "the attachment cannot be decoded: nothing was compared", key: keyAttachmentUnreadable}
	// ErrNoAttachmentCompare reports a message with no attachment that the part or file name names.
	ErrNoAttachmentCompare = &messageError{text: "this message has no attachment with that part or file name", key: keyNoAttachmentCompare}
	// ErrPartNeeded reports a message with several attachments, where the call must name one.
	ErrPartNeeded = &messageError{text: "this message has several attachments: name one with the part parameter, by its part identifier or its file name", key: keyPartNeeded}
	// ErrNoOutgoing reports a message that is not waiting in the outbox.
	ErrNoOutgoing = &messageError{text: "no such message waiting to be sent", key: keyNoOutgoing}
	// ErrAlreadyQueued reports a draft that is already waiting in the outbox.
	ErrAlreadyQueued = &messageError{text: "this draft is already waiting to be sent", key: keyAlreadyQueued}
	// ErrCancelTooLate reports a cancel after the message left the window in which it can be held back.
	ErrCancelTooLate = &messageError{text: "the message has left or is leaving: it can no longer be cancelled", key: keyCancelTooLate}
	// ErrNotUncertain reports a resolve of a message whose send outcome is known or whose state does not allow it.
	ErrNotUncertain = &messageError{text: "only a message whose send outcome is unknown can be resolved", key: keyNotUncertain}
	// ErrScheduleNotFuture reports a scheduled departure that is not after now.
	ErrScheduleNotFuture = &messageError{text: "the scheduled departure is not in the future", key: keyScheduleNotFuture}
	// ErrUnreadableOutbox reports a stored outgoing message that cannot be read: it is kept as it is.
	ErrUnreadableOutbox = &messageError{text: "the stored outgoing message cannot be read: it is kept as it is", key: keyUnreadableOutbox}
	// ErrDraftChanged reports a draft edited while its alerts were being checked: nothing was queued.
	ErrDraftChanged = &messageError{text: "the draft changed while it was being checked: check it again", key: keyDraftChanged}
	// ErrInOutbox reports a discard of a draft already waiting to be sent: it is cancelled instead.
	ErrInOutbox = &messageError{text: "this draft is waiting to be sent: cancel it instead", key: keyInOutbox}
	// ErrExcludedAddress reports a draft whose own addresses fall under an excluded domain: it is refused, as if absent.
	ErrExcludedAddress = &messageError{text: "an address of the draft is under an excluded domain", key: keyExcludedAddress}
	// ErrUnknownSender reports a From that is neither the mailbox address nor a verified send-as alias of it.
	ErrUnknownSender = &messageError{text: "the sender is neither the mailbox address nor a verified alias of it", key: keyUnknownSender}
	// ErrUnreadableAliases reports a stored alias list that cannot be read.
	ErrUnreadableAliases = &messageError{text: "the stored send-as aliases cannot be read", key: keyUnreadableAliases}
	// ErrSenderUnverified reports a scheduled message whose sender is no longer verified at departure.
	ErrSenderUnverified = &messageError{text: "the sender of the message is no longer verified", key: keySenderUnverified}
)

type unreadableStoredMessageError struct {
	id string
}

func (e *unreadableStoredMessageError) Error() string {
	return "the stored copy of message " + e.id + " is unreadable: the next sync fetches it again"
}

func (e *unreadableStoredMessageError) MessageKey() string {
	return keyUnreadableMessage
}

func (e *unreadableStoredMessageError) MessageParams() map[string]any {
	return map[string]any{"ID": e.id}
}

type fieldError struct {
	field string
}

func (e fieldError) Error() string {
	return "the " + e.field + " of the draft is longer than the connector keeps"
}

func (e fieldError) MessageKey() string {
	return keyFieldTooLarge
}

func (e fieldError) MessageParams() map[string]any {
	return map[string]any{"Field": e.field}
}

func (e fieldError) Is(target error) bool {
	return target == ErrFieldTooLarge
}

type apiError struct {
	code int
}

func (e *apiError) Error() string {
	return "Gmail answered status " + strconv.Itoa(e.code)
}

func (e *apiError) MessageKey() string {
	return keyRemoteStatus
}

func (e *apiError) MessageParams() map[string]any {
	return map[string]any{"Status": e.code}
}
