package mail

import (
	"context"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type recordingLabelWriter struct {
	outcomes []error
	calls    int
}

func (w *recordingLabelWriter) relabel(_ context.Context, _ []string, _ mailbox.Change) error {
	w.calls++
	if w.calls <= len(w.outcomes) {
		return w.outcomes[w.calls-1]
	}
	return nil
}
