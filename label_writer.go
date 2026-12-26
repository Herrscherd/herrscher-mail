package mail

import (
	"context"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type labelWriter interface {
	relabel(ctx context.Context, ids []string, change mailbox.Change) error
}
