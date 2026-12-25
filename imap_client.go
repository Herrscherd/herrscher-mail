package mail

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	imapHeaderKeep        = 64 << 10
	imapBodyKeep          = 2 << 20
	imapAddressKeep       = 64 << 10
	imapAddressBlock      = "FROM SENDER REPLY-TO TO CC BCC"
	imapFolderLabelPrefix = "folder:"
	imapFlagSeen          = `\seen`
	imapFlagFlagged       = `\flagged`
	imapAttrSent          = `\sent`
	imapAttrDrafts        = `\drafts`
	imapAttrTrash         = `\trash`
	imapAttrJunk          = `\junk`
	imapAttrNoselect      = `\noselect`
)

type imapFolderInfo struct {
	name  string
	attrs []string
}

type imapSelection struct {
	validity uint32
	modseq   uint64
}

type imapFetch struct {
	seq    uint32
	fields map[string]imapValue
}

func (c *imapConn) list() ([]imapFolderInfo, error) {
	reply, err := c.run(`LIST "" "*"`)
	if err != nil {
		return nil, err
	}
	var folders []imapFolderInfo
	for _, line := range reply.lines {
		if len(line) < 5 || !strings.EqualFold(line[1].text, "LIST") || !line[2].isList {
			continue
		}
		folder := imapFolderInfo{name: line[4].text}
		for _, attr := range line[2].list {
			folder.attrs = append(folder.attrs, strings.ToLower(attr.text))
		}
		if !slices.Contains(folder.attrs, imapAttrNoselect) {
			folders = append(folders, folder)
		}
	}
	return folders, nil
}

func (c *imapConn) examine(name string) (imapSelection, error) {
	reply, err := c.run("EXAMINE " + quoteIMAP(name))
	if err != nil {
		return imapSelection{}, err
	}
	var selection imapSelection
	for _, line := range reply.lines {
		code := responseCode(line)
		switch code.name {
		case "UIDVALIDITY":
			selection.validity, err = parseUint32(code.argument)
		case "HIGHESTMODSEQ":
			selection.modseq, err = parseUint64(code.argument)
		}
		if err != nil {
			return imapSelection{}, ErrIMAPMalformed
		}
	}
	if selection.validity == 0 {
		return imapSelection{}, ErrIMAPMalformed
	}
	return selection, nil
}

func (c *imapConn) searchAll() ([]uint32, error) {
	reply, err := c.run("UID SEARCH ALL")
	if err != nil {
		return nil, err
	}
	var uids []uint32
	for _, line := range reply.lines {
		if len(line) < 2 || !strings.EqualFold(line[1].text, "SEARCH") {
			continue
		}
		for _, value := range line[2:] {
			uid, err := parseUint32(value.text)
			if err != nil {
				return nil, ErrIMAPMalformed
			}
			uids = append(uids, uid)
		}
	}
	return uids, nil
}

func (c *imapConn) fetchHeaders(uids []uint32) ([]imapFetch, error) {
	return c.fetches(fmt.Sprintf("UID FETCH %s (UID FLAGS INTERNALDATE RFC822.SIZE BODY.PEEK[HEADER]<0.%d>)", uidSet(uids), imapHeaderKeep))
}

func (c *imapConn) fetchAddresses(uid uint32) (imapValue, bool, error) {
	return c.fetchSection(uid, fmt.Sprintf("BODY.PEEK[HEADER.FIELDS (%s)]<0.%d>", imapAddressBlock, imapAddressKeep), "BODY[HEADER.FIELDS]")
}

func (c *imapConn) fetchBody(uid uint32) (imapValue, bool, error) {
	return c.fetchSection(uid, fmt.Sprintf("BODY.PEEK[]<0.%d>", imapBodyKeep), "BODY[]")
}

func (c *imapConn) fetchSection(uid uint32, section, key string) (imapValue, bool, error) {
	records, err := c.fetches(fmt.Sprintf("UID FETCH %d (UID %s)", uid, section))
	if err != nil {
		return imapValue{}, false, err
	}
	for _, record := range records {
		if owner, ok := record.uid(); !ok || owner != uid {
			continue
		}
		if value, found := record.fields[key]; found {
			return value, true, nil
		}
	}
	return imapValue{}, false, nil
}

func (c *imapConn) fetchFlags(uids []uint32, since uint64) ([]imapFetch, error) {
	command := fmt.Sprintf("UID FETCH %s (UID FLAGS)", uidSet(uids))
	if since != 0 {
		command = fmt.Sprintf("%s (CHANGEDSINCE %d)", command, since)
	}
	return c.fetches(command)
}

func (c *imapConn) fetches(command string) ([]imapFetch, error) {
	reply, err := c.run(command)
	if err != nil {
		return nil, err
	}
	var records []imapFetch
	for _, line := range reply.lines {
		if len(line) < 4 || !strings.EqualFold(line[2].text, "FETCH") || !line[3].isList {
			continue
		}
		seq, err := parseUint32(line[1].text)
		if err != nil {
			return nil, ErrIMAPMalformed
		}
		records = append(records, imapFetch{seq: seq, fields: fieldsOf(line[3].list)})
	}
	return records, nil
}

func fieldsOf(items []imapValue) map[string]imapValue {
	fields := make(map[string]imapValue)
	for index := 0; index < len(items); {
		field := itemKey(items[index:])
		index += field.consumed
		if index >= len(items) {
			break
		}
		fields[field.name] = items[index]
		index++
	}
	return fields
}

type imapField struct {
	name     string
	consumed int
}

func itemKey(items []imapValue) imapField {
	key := strings.ToUpper(items[0].text)
	if !strings.HasPrefix(key, "BODY[") || strings.Contains(key, "]") {
		return imapField{name: trimPartial(key), consumed: 1}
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
	return imapField{name: name, consumed: consumed}
}

func listedTexts(items []imapValue) string {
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

func (f imapFetch) uid() (uint32, bool) {
	value, found := f.fields["UID"]
	if !found {
		return 0, false
	}
	uid, err := parseUint32(value.text)
	return uid, err == nil
}

func (f imapFetch) flags() []string {
	value, found := f.fields["FLAGS"]
	if !found {
		return nil
	}
	var flags []string
	for _, item := range value.list {
		flags = append(flags, strings.ToLower(item.text))
	}
	return flags
}

func (f imapFetch) internalDate() string {
	return f.fields["INTERNALDATE"].text
}

func (f imapFetch) size() int64 {
	value, err := strconv.ParseInt(f.fields["RFC822.SIZE"].text, 10, 64)
	if err != nil {
		return 0
	}
	return value
}

type imapResponseCode struct {
	name     string
	argument string
}

func responseCode(line []imapValue) imapResponseCode {
	for _, value := range line {
		if value.isList || !strings.HasPrefix(value.text, "[") {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(value.text, "["), "]")
		name, argument, _ := strings.Cut(inner, " ")
		return imapResponseCode{name: strings.ToUpper(name), argument: argument}
	}
	return imapResponseCode{}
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
