package mail

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

const (
	imapHeaderKeep   = 64 << 10
	imapBodyKeep     = 2 << 20
	imapFlagSeen     = `\seen`
	imapFlagFlagged  = `\flagged`
	imapAttrSent     = `\sent`
	imapAttrDrafts   = `\drafts`
	imapAttrTrash    = `\trash`
	imapAttrJunk     = `\junk`
	imapAttrNoselect = `\noselect`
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

func (c *imapConn) fetchBody(uid uint32) (imapValue, error) {
	records, err := c.fetches(fmt.Sprintf("UID FETCH %d (UID BODY.PEEK[]<0.%d>)", uid, imapBodyKeep))
	if err != nil {
		return imapValue{}, err
	}
	for _, record := range records {
		if value, found := record.fields["BODY[]"]; found {
			return value, nil
		}
	}
	return imapValue{}, nil
}

func (c *imapConn) fetchFlags(condstore bool, since uint64) ([]imapFetch, error) {
	if condstore {
		return c.fetches(fmt.Sprintf("UID FETCH 1:* (UID FLAGS) (CHANGEDSINCE %d)", since))
	}
	return c.fetches("UID FETCH 1:* (UID FLAGS)")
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
	for index := 0; index+1 < len(items); index += 2 {
		key := strings.ToUpper(items[index].text)
		if base, _, found := strings.Cut(key, "<"); found {
			key = base
		}
		fields[key] = items[index+1]
	}
	return fields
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
	for index, value := range line {
		if value.isList || !strings.HasPrefix(value.text, "[") {
			continue
		}
		name := strings.ToUpper(strings.TrimPrefix(value.text, "["))
		if index+1 < len(line) {
			return imapResponseCode{name: name, argument: strings.TrimSuffix(line[index+1].text, "]")}
		}
		return imapResponseCode{name: name}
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
