package imap

import (
	"errors"
	"fmt"
	"io"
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

// CopyUID is the place where the server put a message that was moved or copied, when the server reports it.
type CopyUID struct {
	Validity uint32
	UID      uint32
	Found    bool
}

// Move moves one message of the selected folder to another folder in one command, and reports where it landed.
func (c *Client) Move(uid uint32, destination string) (CopyUID, error) {
	reply, err := c.run(fmt.Sprintf("UID MOVE %d %s", uid, quoteIMAP(destination)))
	if err != nil {
		return CopyUID{}, err
	}
	return copyUIDOf(reply, uid), nil
}

// Copy copies one message of the selected folder into another folder, and reports where the copy landed.
func (c *Client) Copy(uid uint32, destination string) (CopyUID, error) {
	reply, err := c.run(fmt.Sprintf("UID COPY %d %s", uid, quoteIMAP(destination)))
	if err != nil {
		return CopyUID{}, err
	}
	return copyUIDOf(reply, uid), nil
}

func copyUIDOf(reply commandReply, uid uint32) CopyUID {
	for _, line := range append(reply.lines, reply.final) {
		code := responseCode(line)
		if code.name == "COPYUID" {
			return parseCopyUID(code.argument, uid)
		}
	}
	return CopyUID{}
}

const copyUIDFields = 3

func parseCopyUID(argument string, uid uint32) CopyUID {
	fields := strings.Fields(argument)
	if len(fields) != copyUIDFields {
		return CopyUID{}
	}
	validity, validityErr := parseUint32(fields[0])
	source, sourceErr := parseUint32(fields[1])
	target, targetErr := parseUint32(fields[2])
	if errors.Join(validityErr, sourceErr, targetErr) != nil || validity == 0 || target == 0 || source != uid {
		return CopyUID{}
	}
	return CopyUID{Validity: validity, UID: target, Found: true}
}

// Expunge removes one message of the selected folder, and only when it carries the deleted flag.
func (c *Client) Expunge(uid uint32) error {
	_, err := c.run(fmt.Sprintf("UID EXPUNGE %d", uid))
	return err
}

// SearchMessageID reports whether a message of the examined folder carries this Message-ID.
func (c *Client) SearchMessageID(messageID string) (bool, error) {
	uids, err := c.searchUIDs("UID SEARCH HEADER Message-ID " + quoteIMAP(messageID))
	return len(uids) > 0, err
}

// Append stores a message in a folder, and sends its bytes only once the server asks for them.
func (c *Client) Append(folder string, message []byte) error {
	if strings.ContainsAny(folder, lineBreaks) {
		return ErrLineBreak
	}
	c.tag++
	tag := fmt.Sprintf("T%d", c.tag)
	c.values, c.left = 0, commandBytes
	if err := c.armDeadline(); err != nil {
		return networkError(err)
	}
	if _, err := fmt.Fprintf(c.conn, "%s APPEND %s {%d}\r\n", tag, quoteIMAP(folder), len(message)); err != nil {
		return networkError(err)
	}
	line, err := c.readLine()
	if err != nil {
		return networkError(err)
	}
	if isTagged(line, tag) {
		if statusErr := statusError(line); statusErr != nil {
			return statusErr
		}
		return ErrMalformed
	}
	if len(line) == 0 || line[0].text != "+" {
		return ErrMalformed
	}
	if _, err = io.WriteString(c.conn, string(message)+"\r\n"); err != nil {
		return &UncertainError{Cause: networkError(err)}
	}
	_, err = c.readReply(tag)
	if err != nil && !errors.Is(err, ErrRefused) {
		return &UncertainError{Cause: err}
	}
	return err
}
