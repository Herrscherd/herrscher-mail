package imap

import (
	"encoding/base64"
	"encoding/binary"
	"strings"
	"unicode/utf16"
)

const utf16UnitBytes = 2

func decodeMailboxName(name string) string {
	var out strings.Builder
	for index := 0; index < len(name); {
		if name[index] != '&' {
			_ = out.WriteByte(name[index])
			index++
			continue
		}
		end := strings.IndexByte(name[index+1:], '-')
		if end < 0 {
			return name
		}
		segment := name[index+1 : index+1+end]
		if segment == "" {
			_ = out.WriteByte('&')
		} else {
			decoded, ok := decodeUTF16Segment(segment)
			if !ok {
				return name
			}
			_, _ = out.WriteString(decoded)
		}
		index += end + len("&-")
	}
	return out.String()
}

func decodeUTF16Segment(segment string) (string, bool) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.ReplaceAll(segment, ",", "/"))
	if err != nil || len(raw)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(raw)/utf16UnitBytes)
	for index := range units {
		units[index] = binary.BigEndian.Uint16(raw[index*utf16UnitBytes:])
	}
	return string(utf16.Decode(units)), true
}
