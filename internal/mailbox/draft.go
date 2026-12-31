package mailbox

import (
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// Bounds a draft keeps: its body, its attachments and the size of one attachment.
const (
	MaxDraftBody        = 256 << 10
	MaxDraftAttachments = 20
	MaxAttachmentBytes  = 25 << 20
)

const (
	maxAttachmentNameBytes = 255
	identifierPattern      = `<[^<>\s\p{Cc}]+>`
)

var (
	messageReference = regexp.MustCompile("^" + identifierPattern + "$")
	identifierInText = regexp.MustCompile(identifierPattern)
)

// Draft is a local message being composed, kept until it is discarded.
type Draft struct {
	ID          string            `json:"id"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	Cc          string            `json:"cc"`
	Bcc         string            `json:"bcc"`
	Subject     string            `json:"subject"`
	Body        string            `json:"body"`
	ReplyTo     string            `json:"reply_to"`
	InReplyTo   string            `json:"in_reply_to"`
	References  string            `json:"references"`
	ThreadID    string            `json:"thread_id,omitempty"`
	Attachments []DraftAttachment `json:"attachments"`
	Created     time.Time         `json:"created"`
	Updated     time.Time         `json:"updated"`
}

// DraftAttachment is a file a draft carries, kept under an internal name.
type DraftAttachment struct {
	Name string `json:"name"`
	File string `json:"file"`
	Size int64  `json:"size"`
	Link bool   `json:"link,omitempty"`
}

// Field names a header of a draft.
type Field string

// Headers of a draft.
const (
	FieldFrom    Field = "From"
	FieldTo      Field = "To"
	FieldCc      Field = "Cc"
	FieldBcc     Field = "Bcc"
	FieldSubject Field = "Subject"
)

// Reason says why a draft or an attachment name is refused.
type Reason string

// Refusal reasons.
const (
	ReasonHeaderBreak       Reason = "a header or a name holds a control character"
	ReasonBadAddress        Reason = "an address list does not parse"
	ReasonBadReference      Reason = "a message reference is not an identifier between angle brackets"
	ReasonFieldTooLarge     Reason = "a header is too long"
	ReasonBodyTooLarge      Reason = "the body is too long"
	ReasonBadAttachmentName Reason = "an attachment name is not a plain file name"
	ReasonCopyUnparsable    Reason = "a list of recipients to copy does not parse"
	ReasonBadLink           Reason = "a shared link is not one https address on one line"
)

// RefusalError is the error a draft or an attachment name is refused with, naming the field when one is at fault.
type RefusalError struct {
	Reason Reason
	Field  Field
}

// Error describes the refusal.
func (r *RefusalError) Error() string {
	text := "the draft is refused: " + string(r.Reason)
	if r.Field == "" {
		return text
	}
	return text + ": " + string(r.Field)
}

// NewDraft returns an empty draft created at the given instant.
func NewDraft(identifier string, now time.Time) Draft {
	now = now.UTC()
	return Draft{ID: identifier, Created: now, Updated: now}
}

// IdentifiersIn returns the message references found in a text, in order.
func IdentifiersIn(text string) []string {
	return identifierInText.FindAllString(text, -1)
}

// IsMessageReference reports whether a text is exactly one message reference between angle brackets.
func IsMessageReference(text string) bool {
	return messageReference.MatchString(text)
}

// ExcludedBy reports whether an address of the draft belongs to an excluded domain.
func (d *Draft) ExcludedBy(exclusions Exclusions) bool {
	return exclusions.Excludes(d.From, d.To, d.Cc, d.Bcc)
}

// SetAttachment adds the attachment, or replaces the one with the same name.
func (d *Draft) SetAttachment(item DraftAttachment) {
	index, found := d.attachment(item.Name)
	if found {
		d.Attachments[index] = item
		return
	}
	d.Attachments = append(d.Attachments, item)
}

// DropAttachment removes the attachment with this name and reports whether there was one.
func (d *Draft) DropAttachment(name string) bool {
	index, found := d.attachment(name)
	if !found {
		return false
	}
	d.Attachments = slices.Delete(d.Attachments, index, index+1)
	return true
}

// HasLink reports whether the draft carries an attachment sent as a link.
func (d *Draft) HasLink() bool {
	return slices.ContainsFunc(d.Attachments, func(item DraftAttachment) bool { return item.Link })
}

// HoldsFile reports whether an attachment of the draft is kept under this internal file name.
func (d *Draft) HoldsFile(file string) bool {
	return slices.ContainsFunc(d.Attachments, func(item DraftAttachment) bool { return item.File == file })
}

// HasAttachment reports whether the draft already holds an attachment with this name.
func (d *Draft) HasAttachment(name string) bool {
	_, found := d.attachment(name)
	return found
}

func (d *Draft) attachment(name string) (int, bool) {
	index := slices.IndexFunc(d.Attachments, func(item DraftAttachment) bool { return item.Name == name })
	return index, index >= 0
}

// AttachmentName returns the name an attachment is kept under, refused unless it is a plain file name.
func AttachmentName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if plainFileName(name) {
		return name, nil
	}
	return "", refuse(ReasonBadAttachmentName, "")
}

func plainFileName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, ".") &&
		len(name) <= maxAttachmentNameBytes && !strings.ContainsAny(name, `/\:`) && !hasControl(name)
}

// Validate returns the refusal of the first header, address, reference or body of the draft that is not acceptable.
func (d *Draft) Validate() error {
	headers := []struct {
		field Field
		value string
	}{
		{FieldFrom, d.From}, {FieldTo, d.To}, {FieldCc, d.Cc}, {FieldBcc, d.Bcc}, {FieldSubject, d.Subject},
	}
	for _, header := range headers {
		if hasControl(header.value) {
			return refuse(ReasonHeaderBreak, "")
		}
		if len(header.value) > MaxFieldBytes {
			return refuse(ReasonFieldTooLarge, header.field)
		}
	}
	for _, list := range []string{d.From, d.To, d.Cc, d.Bcc} {
		if !validAddressList(list) {
			return refuse(ReasonBadAddress, "")
		}
	}
	if !validReferences(d.InReplyTo) || !validReferences(d.References) {
		return refuse(ReasonBadReference, "")
	}
	if len(d.Body) > MaxDraftBody {
		return refuse(ReasonBodyTooLarge, "")
	}
	return nil
}

func refuse(reason Reason, field Field) error {
	return &RefusalError{Reason: reason, Field: field}
}

func hasControl(value string) bool {
	return strings.IndexFunc(value, unicode.IsControl) >= 0
}

func validAddressList(list string) bool {
	if strings.TrimSpace(list) == "" {
		return true
	}
	_, err := mail.ParseAddressList(list)
	return err == nil
}

func validReferences(list string) bool {
	return !slices.ContainsFunc(strings.Fields(list), func(identifier string) bool {
		return !messageReference.MatchString(identifier)
	})
}
