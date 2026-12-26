package mail

import "github.com/Herrscherd/herrscher-mail/internal/mailbox"

type placement struct {
	mailbox.Placement

	unreadable error
}

func (a *account) placement() (placement, error) {
	layout, err := a.placementForEdit()
	if err != nil {
		return placement{}, err
	}
	return layout, layout.unreadable
}

func (a *account) placementForEdit() (placement, error) {
	lib, err := a.openLibrary()
	if err != nil {
		return placement{}, err
	}
	return lib.layout()
}

func (l *library) layout() (placement, error) {
	labels, err := l.Labels()
	if err != nil {
		return placement{}, err
	}
	snoozes, snoozesErr := l.Snoozes()
	return placement{Placement: mailbox.NewPlacement(labels, snoozes), unreadable: snoozesErr}, nil
}
