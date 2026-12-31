package mail

import (
	"context"

	"github.com/Herrscherd/herrscher-mail/internal/mailbox"
)

type deferredWriter struct {
	open   func(ctx context.Context, change mailbox.Change) (labelWriter, func(), error)
	writer labelWriter
	closer func()
	err    error
	opened bool
}

func (d *deferredWriter) relabel(ctx context.Context, ids []string, change mailbox.Change) error {
	if _, err := planIMAP(change); err != nil {
		return unsent(err)
	}
	if !d.opened {
		d.opened = true
		var err error
		d.writer, d.closer, err = d.open(ctx, change)
		if err != nil {
			d.err = &writerOpenError{err: err}
		}
	}
	if d.err != nil {
		return d.err
	}
	return d.writer.relabel(ctx, ids, change)
}

func (d *deferredWriter) close() {
	if d.closer != nil {
		d.closer()
	}
}
