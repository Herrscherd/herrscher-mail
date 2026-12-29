package mail

import (
	"errors"
	"slices"

	"github.com/Herrscherd/herrscher-mail/internal/disk"
)

const imapMovesFile = "imap_moves.json"

type imapMove struct {
	Identity string `json:"identity"`
	Folder   string `json:"folder"`
	Validity uint32 `json:"validity"`
	UID      uint32 `json:"uid"`
}

func (l *library) imapMoves() ([]imapMove, error) {
	var moves []imapMove
	_, err := l.ReadJSON(imapMovesFile, &moves)
	if errors.Is(err, disk.ErrCorrupt) {
		return nil, ErrIMAPMoves
	}
	return moves, err
}

func (l *library) appendIMAPMove(move imapMove) error {
	moves, err := l.imapMoves()
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(moves, func(entry imapMove) bool { return entry.Identity == move.Identity })
	return l.WriteJSON(imapMovesFile, append(kept, move))
}

func (l *library) dropIMAPMoves(applied []imapMove) error {
	moves, err := l.imapMoves()
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(moves), func(move imapMove) bool {
		return slices.Contains(applied, move)
	})
	if len(kept) == len(moves) {
		return nil
	}
	return l.WriteJSON(imapMovesFile, kept)
}
