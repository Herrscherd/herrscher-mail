// Package imap speaks the read side of IMAP over TLS, within bounds that a hostile server cannot exceed.
package imap

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// HeaderKeep is the number of bytes of a message header that FetchHeaders asks for.
const HeaderKeep = 64 << 10

var partNumber = regexp.MustCompile(`^\d+(\.\d+)*$`)

const (
	onlyPart     = "1"
	bodyKeep     = 2 << 20
	addressKeep  = 64 << 10
	addressBlock = "FROM SENDER REPLY-TO TO CC BCC"
	attrNoselect = `\noselect`
)

// Folder is a folder of the server under its raw name, with its attributes in lower case.
type Folder struct {
	Name  string
	Attrs []string
}

// DecodedName returns the name of the folder decoded from modified UTF-7, or the raw name when it is not valid.
func (f Folder) DecodedName() string {
	return decodeMailboxName(f.Name)
}

// Selection is the state of an opened folder; Modseq is zero when the server does not report one.
type Selection struct {
	Validity  uint32
	Modseq    uint64
	Writable  bool
	Permanent []string
}

// Keeps reports whether the folder stores the flag, which the server lists or covers with \*.
func (s Selection) Keeps(flag string) bool {
	return slices.ContainsFunc(s.Permanent, func(item string) bool {
		return item == `\*` || strings.EqualFold(item, flag)
	})
}

// Section is a part of a message, marked when it was cut at the bound of the client.
type Section struct {
	Text      string
	Truncated bool
}

// Fetch is the answer of the server about one message.
type Fetch struct {
	fields map[string]value
}

// List returns the folders that can be opened.
func (c *Client) List() ([]Folder, error) {
	reply, err := c.run(`LIST "" "*"`)
	if err != nil {
		return nil, err
	}
	var folders []Folder
	for _, line := range reply.lines {
		if len(line) < 5 || !strings.EqualFold(line[1].text, "LIST") || !line[2].isList {
			continue
		}
		folder := Folder{Name: line[4].text}
		for _, attr := range line[2].list {
			folder.Attrs = append(folder.Attrs, strings.ToLower(attr.text))
		}
		if !slices.Contains(folder.Attrs, attrNoselect) {
			folders = append(folders, folder)
		}
	}
	return folders, nil
}

// Examine opens a folder read-only.
func (c *Client) Examine(name string) (Selection, error) {
	return c.openFolder("EXAMINE " + quoteIMAP(name))
}

func (c *Client) openFolder(command string) (Selection, error) {
	reply, err := c.run(command)
	if err != nil {
		return Selection{}, err
	}
	return selectionOf(reply)
}

func selectionOf(reply commandReply) (Selection, error) {
	var selection Selection
	for _, line := range reply.lines {
		code := responseCode(line)
		var err error
		switch code.name {
		case "UIDVALIDITY":
			selection.Validity, err = parseUint32(code.argument)
		case "HIGHESTMODSEQ":
			selection.Modseq, err = parseUint64(code.argument)
		case "PERMANENTFLAGS":
			selection.Permanent = strings.Fields(strings.Trim(code.argument, "()"))
		}
		if err != nil {
			return Selection{}, ErrMalformed
		}
	}
	if selection.Validity == 0 {
		return Selection{}, ErrMalformed
	}
	selection.Writable = responseCode(reply.final).name == "READ-WRITE"
	return selection, nil
}

// SearchAll returns the UID of every message of the opened folder.
func (c *Client) SearchAll() ([]uint32, error) {
	return c.searchUIDs("UID SEARCH ALL")
}

func (c *Client) searchUIDs(command string) ([]uint32, error) {
	reply, err := c.run(command)
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, line := range reply.lines {
		if len(line) < 2 || !strings.EqualFold(line[1].text, "SEARCH") {
			continue
		}
		for _, item := range line[2:] {
			uid, err := parseUint32(item.text)
			if err != nil {
				return nil, ErrMalformed
			}
			uids = append(uids, uid)
		}
	}
	return uids, nil
}

// FetchHeaders returns the flags, date, size and header of messages, without marking them as read.
func (c *Client) FetchHeaders(uids []uint32) ([]Fetch, error) {
	return c.fetches(fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[HEADER]<0.%d>)", uidSet(uids), HeaderKeep))
}

// FetchAddresses returns only the address headers of a message, and false when the message is gone.
func (c *Client) FetchAddresses(uid uint32) (Section, bool, error) {
	return c.fetchSection(uid, fmt.Sprintf("BODY.PEEK[HEADER.FIELDS (%s)]<0.%d>", addressBlock, addressKeep), "BODY[HEADER.FIELDS]")
}

// FetchBody returns a message without marking it as read, and false when the message is gone.
func (c *Client) FetchBody(uid uint32) (Section, bool, error) {
	return c.fetchSection(uid, fmt.Sprintf("BODY.PEEK[]<0.%d>", bodyKeep), "BODY[]")
}

// PartSection is a MIME part of a message as the server sent it: its raw header and its raw body, the body cut at the limit when Truncated is set, the header being the one of the message when its only part has none, and Missing when the server sent no such part.
type PartSection struct {
	Header    string
	Body      string
	Truncated bool
	Missing   bool
}

// FetchPart returns the raw header and raw body of a MIME part without marking the message as read, the body cut at limit bytes, and false when the message is gone.
func (c *Client) FetchPart(uid uint32, part string, limit int) (PartSection, bool, error) {
	if !partNumber.MatchString(part) {
		return PartSection{}, false, ErrMalformed
	}
	c.wide = limit + 1
	defer func() { c.wide = 0 }()
	records, err := c.fetches(fmt.Sprintf("UID FETCH %d (UID BODY.PEEK[HEADER]<0.%d> BODY.PEEK[%s.MIME]<0.%d> BODY.PEEK[%s]<0.%d>)", uid, HeaderKeep, part, HeaderKeep, part, limit+1))
	if err != nil {
		return PartSection{}, false, err
	}
	for _, record := range records {
		if owner, ok := record.UID(); !ok || owner != uid {
			continue
		}
		return record.part(part, limit), true, nil
	}
	return PartSection{}, false, nil
}

func (f Fetch) part(number string, limit int) PartSection {
	body, found := f.fields["BODY["+number+"]"]
	if !found || body.isNil() {
		return PartSection{Missing: true}
	}
	section := PartSection{Body: body.text}
	if body.truncated || len(section.Body) > limit {
		section.Body, section.Truncated = section.Body[:min(limit, len(section.Body))], true
	}
	if header := f.fields["BODY["+number+".MIME]"]; !header.isNil() {
		section.Header = header.text
	}
	if number == onlyPart && strings.TrimSpace(section.Header) == "" {
		section.Header = f.fields["BODY[HEADER]"].text
	}
	return section
}

func (c *Client) fetchSection(uid uint32, section, key string) (Section, bool, error) {
	records, err := c.fetches(fmt.Sprintf("UID FETCH %d (UID %s)", uid, section))
	if err != nil {
		return Section{}, false, err
	}
	for _, record := range records {
		if owner, ok := record.UID(); !ok || owner != uid {
			continue
		}
		if item, found := record.fields[key]; found {
			return Section{Text: item.text, Truncated: item.truncated}, true, nil
		}
	}
	return Section{}, false, nil
}

// FetchFlags returns the flags of messages, only those changed after since when it is not zero.
func (c *Client) FetchFlags(uids []uint32, since uint64) ([]Fetch, error) {
	command := fmt.Sprintf("UID FETCH %s (UID FLAGS)", uidSet(uids))
	if since != 0 {
		command = fmt.Sprintf("%s (CHANGEDSINCE %d)", command, since)
	}
	return c.fetches(command)
}

func (c *Client) fetches(command string) ([]Fetch, error) {
	reply, err := c.run(command)
	if err != nil {
		return nil, err
	}
	var records []Fetch
	for _, line := range reply.lines {
		if len(line) < 4 || !strings.EqualFold(line[2].text, "FETCH") || !line[3].isList {
			continue
		}
		if _, err := parseUint32(line[1].text); err != nil {
			return nil, ErrMalformed
		}
		records = append(records, Fetch{fields: fieldsOf(line[3].list)})
	}
	return records, nil
}

func fieldsOf(items []value) map[string]value {
	fields := make(map[string]value)
	for index := 0; index < len(items); {
		key := itemKey(items[index:])
		index += key.consumed
		if index >= len(items) {
			break
		}
		fields[key.name] = items[index]
		index++
	}
	return fields
}

type fieldKey struct {
	name     string
	consumed int
}

func itemKey(items []value) fieldKey {
	key := strings.ToUpper(items[0].text)
	if !strings.HasPrefix(key, "BODY[") || strings.Contains(key, "]") {
		return fieldKey{name: trimPartial(key), consumed: 1}
	}
	var section strings.Builder
	_, _ = section.WriteString(key)
	consumed := 1
	for ; consumed < len(items) && !strings.Contains(section.String(), "]"); consumed++ {
		if items[consumed].isList {
			_, _ = section.WriteString(" (" + listedTexts(items[consumed].list) + ")")
			continue
		}
		_, _ = section.WriteString(items[consumed].text)
	}
	name := trimPartial(section.String())
	if strings.HasPrefix(name, "BODY[HEADER.FIELDS") {
		name = "BODY[HEADER.FIELDS]"
	}
	return fieldKey{name: name, consumed: consumed}
}

func listedTexts(items []value) string {
	texts := make([]string, len(items))
	for index := range items {
		texts[index] = items[index].text
	}
	return strings.Join(texts, " ")
}

func trimPartial(key string) string {
	base, _, _ := strings.Cut(key, "<")
	return base
}

// UID returns the UID of the message, and false when the server did not send one.
func (f Fetch) UID() (uint32, bool) {
	raw, found := f.fields["UID"]
	if !found {
		return 0, false
	}
	uid, err := parseUint32(raw.text)
	return uid, err == nil
}

// Flags returns the flags of the message in lower case.
func (f Fetch) Flags() []string {
	raw, found := f.fields["FLAGS"]
	if !found {
		return nil
	}
	var flags []string
	for _, item := range raw.list {
		flags = append(flags, strings.ToLower(item.text))
	}
	return flags
}

// InternalDate returns the date of arrival as the server wrote it.
func (f Fetch) InternalDate() string {
	return f.fields["INTERNALDATE"].text
}

// Size returns the size that the server announces, zero when it is missing or not a number.
func (f Fetch) Size() int64 {
	size, err := strconv.ParseInt(f.fields["RFC822.SIZE"].text, 10, 64)
	if err != nil {
		return 0
	}
	return size
}

// Header returns the header of the message, and false when the server did not send it.
func (f Fetch) Header() (Section, bool) {
	raw, found := f.fields["BODY[HEADER]"]
	return Section{Text: raw.text, Truncated: raw.truncated}, found
}

type statusCode struct {
	name     string
	argument string
}

func responseCode(line []value) statusCode {
	for _, item := range line {
		if item.isList || !strings.HasPrefix(item.text, "[") {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(item.text, "["), "]")
		name, argument, _ := strings.Cut(inner, " ")
		return statusCode{name: strings.ToUpper(name), argument: argument}
	}
	return statusCode{}
}

func uidSet(uids []uint32) string {
	parts := make([]string, len(uids))
	for index, uid := range uids {
		parts[index] = strconv.FormatUint(uint64(uid), 10)
	}
	return strings.Join(parts, ",")
}

func parseUint32(text string) (uint32, error) {
	value, err := strconv.ParseUint(text, 10, 32)
	return uint32(value), err
}

func parseUint64(text string) (uint64, error) {
	return strconv.ParseUint(text, 10, 64)
}
