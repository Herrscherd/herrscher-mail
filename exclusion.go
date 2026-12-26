package mail

import (
	"errors"
	"fmt"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

func parseExclusions(raw string) (mailbox.Exclusions, error) {
	excluded, err := mailbox.ParseExclusions(raw)
	var bad mailbox.BadDomainError
	if errors.As(err, &bad) {
		return nil, fmt.Errorf("%q: %w", bad.Domain, ErrBadExclusion)
	}
	return excluded, err
}
