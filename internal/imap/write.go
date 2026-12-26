package imap

import (
	"fmt"
	"strings"
)

// Flags that the writer sets on a message, as the server names them.
const (
	FlagSeen    = `\Seen`
	FlagFlagged = `\Flagged`
)

// Capabilities says which of the commands that move a message the server offers.
type Capabilities struct {
	Move    bool
	UIDPlus bool
}

// Select opens a folder for changes, and reports whether the server granted write access.
func (c *Client) Select(name string) (Selection, error) {
	return c.openFolder("SELECT " + quoteIMAP(name))
}

// Capabilities returns the capabilities the server announces after login.
func (c *Client) Capabilities() (Capabilities, error) {
	reply, err := c.run("CAPABILITY")
	if err != nil {
		return Capabilities{}, err
	}
	var found Capabilities
	for _, line := range reply.lines {
		if len(line) < 2 || !strings.EqualFold(line[1].text, "CAPABILITY") {
			continue
		}
		for _, item := range line[2:] {
			switch strings.ToUpper(item.text) {
			case "MOVE":
				found.Move = true
			case "UIDPLUS":
				found.UIDPlus = true
			}
		}
	}
	return found, nil
}

// SetFlag adds or removes one flag on messages of the selected folder, without answering with their state.
func (c *Client) SetFlag(uids []uint32, flag string, enabled bool) error {
	sign := "-"
	if enabled {
		sign = "+"
	}
	_, err := c.run(fmt.Sprintf("UID STORE %s %sFLAGS.SILENT (%s)", uidSet(uids), sign, flag))
	return err
}

// Move moves one message of the selected folder to another folder in one command.
func (c *Client) Move(uid uint32, destination string) error {
	_, err := c.run(fmt.Sprintf("UID MOVE %d %s", uid, quoteIMAP(destination)))
	return err
}

// Copy copies one message of the selected folder into another folder.
func (c *Client) Copy(uid uint32, destination string) error {
	_, err := c.run(fmt.Sprintf("UID COPY %d %s", uid, quoteIMAP(destination)))
	return err
}

// Expunge removes one message of the selected folder, and only when it carries the deleted flag.
func (c *Client) Expunge(uid uint32) error {
	_, err := c.run(fmt.Sprintf("UID EXPUNGE %d", uid))
	return err
}
