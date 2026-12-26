package mailbox

// Store keeps the synced messages of one mailbox, each under its identifier.
type Store interface {
	Get(identifier string) (Message, error)
	Put(message Message) error
	Remove(identifier string) error
	Has(identifier string) bool
	List() []Message
	Unreadable() []string
}
