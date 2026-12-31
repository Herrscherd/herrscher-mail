package mail

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
)

const fakeIMAPPermanent = `\Seen \Flagged \Deleted \*`

func (f *fakeIMAPFolder) permanentFlags() string {
	if f.permanent == "" {
		return fakeIMAPPermanent
	}
	return f.permanent
}

func (s *fakeIMAPSession) selectFolder(tag, name string) {
	folder := s.lookup(name)
	if folder == nil {
		s.write(tag + " NO [NONEXISTENT] no such mailbox\r\n")
		return
	}
	s.chosen = folder
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	access := "READ-WRITE"
	if folder.readOnly {
		access = "READ-ONLY"
	}
	s.writable = !folder.readOnly
	s.write(fmt.Sprintf("* %d EXISTS\r\n* OK [UIDVALIDITY %d] UIDs valid\r\n* OK [HIGHESTMODSEQ %d] highest\r\n* OK [PERMANENTFLAGS (%s)] flags\r\n%s OK [%s] SELECT completed\r\n",
		len(folder.messages), folder.validity, s.fake.modseq, folder.permanentFlags(), tag, access))
}

func (s *fakeIMAPSession) mutate(tag, verb, args string) bool {
	s.fake.mu.Lock()
	refuse, refusedVerb, move, uidPlus := s.fake.refuseWrites, s.fake.refuseVerb, s.fake.move, s.fake.uidPlus
	s.fake.mu.Unlock()
	if refuse || verb == refusedVerb {
		s.write(tag + " NO [CANNOT] writes refused\r\n")
		return false
	}
	if !s.writable || s.chosen == nil {
		s.write(tag + " NO the folder is read only\r\n")
		return false
	}
	switch {
	case verb == "STORE":
		s.store(args)
	case verb == "COPY":
		return s.transfer(tag, args, false)
	case verb == "MOVE" && move:
		moved := s.transfer(tag, args, true)
		s.fake.runMoveHook()
		return moved
	case verb == "EXPUNGE" && uidPlus:
		s.expunge(args)
	default:
		s.write(tag + " BAD command not offered\r\n")
		return false
	}
	return s.finish(tag, verb)
}

func (s *fakeIMAPSession) finish(tag, verb string) bool {
	return s.finishWith(tag, "", verb)
}

func (s *fakeIMAPSession) finishWith(tag, code, verb string) bool {
	s.fake.mu.Lock()
	dropped := s.fake.dropAfterSend
	s.fake.mu.Unlock()
	if dropped {
		return true
	}
	s.write(tag + " OK " + code + verb + " completed\r\n")
	return false
}

func (s *fakeIMAPSession) store(args string) {
	set, item, _ := strings.Cut(args, " ")
	head, list, _ := strings.Cut(item, "(")
	flags := strings.Fields(strings.TrimSuffix(list, ")"))
	adding := strings.HasPrefix(head, "+")
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	for _, message := range s.chosen.messages {
		if !inSet(set, message.uid) {
			continue
		}
		for _, flag := range flags {
			if !s.chosen.keeps(flag) {
				continue
			}
			message.flags = updateFlag(message.flags, flag, adding)
		}
		s.fake.modseq++
		message.modseq = s.fake.modseq
	}
}

func (f *fakeIMAPFolder) keeps(flag string) bool {
	return slices.Contains(strings.Fields(f.permanentFlags()), flag) || slices.Contains(strings.Fields(f.permanentFlags()), `\*`)
}

func updateFlag(flags []string, flag string, adding bool) []string {
	if !adding {
		return slices.DeleteFunc(flags, func(current string) bool { return current == flag })
	}
	if slices.Contains(flags, flag) {
		return flags
	}
	return append(flags, flag)
}

func (s *fakeIMAPSession) transfer(tag, args string, moving bool) bool {
	uidText, destination, _ := strings.Cut(args, " ")
	parsed, err := strconv.ParseUint(uidText, 10, 32)
	if err != nil {
		s.write(tag + " BAD uid\r\n")
		return false
	}
	uid := uint32(parsed)
	target := s.lookup(unquoteIMAP(destination))
	if target == nil {
		s.write(tag + " NO [TRYCREATE] no such mailbox\r\n")
		return false
	}
	code, placed := s.placeCopy(uid, target, moving)
	if !placed {
		s.write(tag + " NO no such message\r\n")
		return false
	}
	return s.finishWith(tag, code, map[bool]string{true: "MOVE", false: "COPY"}[moving])
}

func (s *fakeIMAPSession) placeCopy(uid uint32, target *fakeIMAPFolder, moving bool) (string, bool) {
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	for _, message := range s.chosen.messages {
		if message.uid != uid {
			continue
		}
		s.fake.modseq++
		arrival := allocUID(target)
		appended := &fakeIMAPMessage{uid: arrival, raw: message.raw, flags: slices.Clone(message.flags), modseq: s.fake.modseq}
		target.messages = append(target.messages, appended)
		if moving {
			s.chosen.messages = slices.DeleteFunc(s.chosen.messages, func(current *fakeIMAPMessage) bool { return current == message })
		}
		return s.copyUIDCode(target, uid, arrival), true
	}
	return "", false
}

func (s *fakeIMAPSession) copyUIDCode(target *fakeIMAPFolder, source, arrival uint32) string {
	if !s.fake.uidPlus || s.fake.copyUIDGone || s.fake.copyUIDGoneOf == source {
		return ""
	}
	reported := arrival
	if s.fake.copyUIDLie != 0 {
		reported = s.fake.copyUIDLie
	}
	return fmt.Sprintf("[COPYUID %d %d %d] ", target.validity, source, reported)
}

func (s *fakeIMAPSession) expunge(args string) {
	parsed, err := strconv.ParseUint(args, 10, 32)
	if err != nil {
		return
	}
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	s.chosen.messages = slices.DeleteFunc(s.chosen.messages, func(message *fakeIMAPMessage) bool {
		return uint64(message.uid) == parsed && slices.Contains(message.flags, `\Deleted`)
	})
}

func (f *fakeIMAP) setMoveSupport(move, uidPlus bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.move = move
	f.uidPlus = uidPlus
}

func (f *fakeIMAP) setRefuseWrites(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuseWrites = on
}

func (f *fakeIMAP) setRefuseLogin(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuseLogin = on
}

func (f *fakeIMAP) setRefuseVerb(verb string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refuseVerb = verb
}

func (f *fakeIMAP) setDropAfterSend(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.dropAfterSend = on
}

func (f *fakeIMAP) setReadOnly(folder *fakeIMAPFolder, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder.readOnly = on
}

func (f *fakeIMAP) setPermanent(folder *fakeIMAPFolder, flags string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	folder.permanent = flags
}

func (f *fakeIMAP) flagsOf(folder *fakeIMAPFolder, uid uint32) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, message := range folder.messages {
		if message.uid == uid {
			return slices.Clone(message.flags)
		}
	}
	return nil
}

func messageMatches(message *fakeIMAPMessage, criterion string) bool {
	value, headerSearch := strings.CutPrefix(criterion, "HEADER Message-ID ")
	if !headerSearch {
		return true
	}
	return strings.Contains(message.raw, "Message-ID: "+unquoteIMAP(value)+"\r\n")
}

func (s *fakeIMAPSession) appendMessage(tag, rest string) bool {
	cut := strings.LastIndex(rest, " {")
	if cut < 0 || !strings.HasSuffix(rest, "}") {
		s.write(tag + " BAD arguments\r\n")
		return false
	}
	size, err := strconv.Atoi(rest[cut+2 : len(rest)-1])
	if err != nil {
		s.write(tag + " BAD literal size\r\n")
		return false
	}
	mailbox := rest[:cut]
	if flags := strings.LastIndex(mailbox, " ("); flags >= 0 && strings.HasSuffix(mailbox, ")") {
		mailbox = mailbox[:flags]
	}
	folder := s.lookup(unquoteIMAP(mailbox))
	if folder == nil {
		s.write(tag + " NO [TRYCREATE] no such mailbox\r\n")
		return false
	}
	s.write("+ go ahead\r\n")
	literal := make([]byte, size)
	if _, err := io.ReadFull(s.reader, literal); err != nil {
		return true
	}
	if _, err := s.reader.ReadString('\n'); err != nil {
		return true
	}
	s.fake.add(folder, string(literal))
	s.write(tag + " OK APPEND completed\r\n")
	return false
}

func (f *fakeIMAP) uidsIn(folder *fakeIMAPFolder) []uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var uids []uint32
	for _, message := range folder.messages {
		uids = append(uids, message.uid)
	}
	return uids
}
