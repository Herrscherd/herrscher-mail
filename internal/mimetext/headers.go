package mimetext

// Header names of a message, as written on the wire and read back by the mail package.
const (
	HeaderFrom          = "From"
	HeaderSender        = "Sender"
	HeaderReplyTo       = "Reply-To"
	HeaderTo            = "To"
	HeaderCc            = "Cc"
	HeaderBcc           = "Bcc"
	HeaderSubject       = "Subject"
	HeaderMessageID     = "Message-ID"
	HeaderInReplyTo     = "In-Reply-To"
	HeaderReferences    = "References"
	HeaderDate          = "Date"
	HeaderAutoSubmitted = "Auto-Submitted"
)

const (
	headerMIMEVersion = "MIME-Version"
	headerContentType = "Content-Type"
	headerTransfer    = "Content-Transfer-Encoding"
	headerDisposition = "Content-Disposition"
)
