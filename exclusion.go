package mail

import (
	"errors"
	"fmt"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func parseExclusions(raw string) (mailbox.Exclusions, error) {
	excluded, err := mailbox.ParseExclusions(raw)
	if bad, found := errors.AsType[mailbox.BadDomainError](err); found {
		return mailbox.Exclusions{}, fmt.Errorf("%q: %w", bad.Domain, ErrBadExclusion)
	}
	return excluded, err
}
