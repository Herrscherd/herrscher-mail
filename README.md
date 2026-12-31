# herrscher-mail

**The mail connector of herrscher.** It gives the `mail` family its kinds
(Gmail first) and its operations, and owns everything the providers need.
herrscher does the rest: the verbs, the self tools, the access of each agent,
the approval of each write, the journal and the local files.

## Synchronisation

The host calls the connector's sync every 5 seconds. Each call first sends the
queued messages that are due (see Sending below), then runs a Gmail pass only
when the last one is at least 5 minutes old, so a departure never waits for
the mailbox and the mailbox is not read more often than before. A pass of the
Gmail connector runs five phases in order, each with its own
position saved on disk, all within one budget of 500 Gmail requests, retries
included:

1. **History.** `users.history.list` is followed from the saved history
   identifier. A label change or a `messagesDeleted` event is applied, and the
   cursor moves to the last identifier once the changes it covers are written.
2. **Listing.** When a listing is pending, the mailbox is listed with
   `includeSpamTrash=true` and each unknown message is fetched. The listing
   examines at most 5000 messages, and a message that arrives during a listing
   is picked up by the next pass. A new message takes two requests, headers then
   content: a pass with a single request left does not start one.
3. **Verification.** After a listing, or when the cursor was refused, each
   stored message is checked with `format=minimal`. Its labels are updated, and
   it is removed only when Gmail answers 404. A message is also removed when
   a `messagesDeleted` event for it is applied in the history phase.
4. **Release.** A snoozed message whose date has passed is put back in the
   inbox: `INBOX` and `UNREAD` are added remotely, then the local copy is
   updated and the date is forgotten. A release that fails keeps its date and
   is tried again by the next pass.
5. **Retry.** The messages that failed on their own are tried again, as
   described below.

A history cursor that Gmail no longer accepts (HTTP 404), or a history answer
without a history identifier, takes a new cursor before the listing and the
verification are started again. The failure of a pass never deletes a message:
only a deletion confirmed by Gmail, an exclusion or the storage cap does. The
next pass resumes from the saved positions.

Failures come in two kinds. A general failure (HTTP 401, 403 or 429, a lost
connection, a spent budget) stops the pass, after the retries that a 429 and a
403 for a quota are given. It changes no position and puts no message on the
retry list. The rules step has its own limits, described under Rules. A server
error (HTTP 5xx) that persists after the retries belongs to one message: the
message is put on the retry list, the position moves past it, and the pass stops
with the error. Its stored copy, if it has one, stays in place.

The retry list is saved with the sync state. Its messages are tried again in the
last phase of each pass, after the history, the listing and the verification,
together with the messages whose local file cannot be read. A message that
answers again is stored or updated; a message that answers 404 or is excluded
leaves the list. A message that still answers 5xx moves to the end of the list
and stops the pass, so the other messages on the list get their turn in the
following passes.

- A message that is absent from a listing is never removed on that fact alone.
- A message whose metadata or minimal answer is unreadable (too large or not
  JSON) is put on the retry list and the pass goes on. Its stored copy, if it
  has one, stays as it was until a readable answer updates it, so a label change
  or a deletion on Gmail reaches it only when that answer is readable again.
- A Gmail identifier that is not a valid message identifier is skipped before
  any request is sent for it.
- A full message whose answer is too large or unreadable is stored with its
  headers and snippet and marked `truncated`.

## IMAP

The `imap` kind reads a mailbox over IMAP, for example Proton Mail through
Proton Mail Bridge. It sends only when the `smtp_host` setting is given: the
message then leaves over SMTP with the same user and password. Without
`smtp_host`, nothing is sent. Local drafts and follow-ups work as on a Gmail box.
Rules run on an IMAP mailbox as they do on Gmail. The changes written to the IMAP
server are the ones listed under Writes, and the copy of a sent message (see Sending).

Settings: `host`, `port` (993 for TLS, 143 for STARTTLS), `security` (`tls` by
default, or `starttls`; any other value is refused), `user`, `address` (the
user by default), `aliases` (optional), `fingerprint` (optional SHA-256 of the
server certificate, in hexadecimal, colons allowed), `exclude`, `followup`, and
the password as a secret.

SMTP settings: `smtp_host` (its presence enables sending), `smtp_port` (465 for
`tls`, 587 by default for `starttls`), `smtp_security` (`starttls` by default, or
`tls`; any other value is refused), and `smtp_fingerprint` (optional SHA-256 of
the SMTP server certificate, same rules as `fingerprint`). The SMTP server must
offer STARTTLS in `starttls` mode and AUTH PLAIN after the encryption starts; the
password is never sent in clear.

Sending:
- The envelope sender is the `address` setting or one of the `aliases`. Bcc
  recipients are given to the server but are not written in the message headers,
  and the copy kept in the `\Sent` folder does not keep them either.
- A refusal with a 5xx code before the message data is accepted (sender, one
  recipient, or the data) sends nothing and returns the draft with an operator
  notice. A 4xx code or a lost connection before the data is retried.
- A 4xx code received after the data is retried, because the server did not
  accept the message. A 5xx code received after the data returns the draft with
  an operator notice.
- A connection cut after the data was sent is uncertain: the message is marked
  uncertain with an operator notice and is never sent again. So is any answer
  after the data that is neither final nor an error (a 1xx or 3xx code).
- After a successful send, the message is appended to the folder the server marks
  `\Sent`, unless a message with the same Message-ID is already there. If that copy
  cannot be stored, the message stays sent, an operator notice says so, and it is
  not sent again. A mailbox without a `\Sent` folder gets that notice on every send.
  If the process stops after the send is recorded and before its copy is kept,
  the next start raises that same notice once: the copy may already be there, so
  the sent folder must be checked, and nothing is sent again.

The `aliases` setting is the only list of the other addresses of a mailbox, since
IMAP has no command that lists them: your other addresses, comma-separated. Each
one is offered as a sender, like the `address`, and is accepted as the From of a
draft and of a send. The follow-ups and the recipients of a reply also count them
as yours. An entry that is not a bare address is refused (`ErrIMAPAliases`).

Security:
- Without a fingerprint, the certificate chain must verify for the host. A
  self-signed certificate is refused, and no option ignores certificate errors.
- With a fingerprint, the SHA-256 of the leaf certificate must match it, and
  the chain and host name are not checked. A refusal reports the fingerprint
  seen, so the operator can compare it.
- STARTTLS must be advertised in CAPABILITY before the upgrade. A server that
  does not offer it, or that sends data before the handshake ends, is refused
  before LOGIN.
- The password is sent only after the handshake. It never appears in an error
  or in the output, even when the server echoes it.

Sync:
- Folders come from LIST, and `\Noselect` folders are skipped. A folder name
  with a line break or a NUL is skipped too, and the pass then reports
  `ErrIMAPFolderName`. Names are decoded from modified UTF-7 for the labels.
  INBOX, `\Sent`, `\Drafts`, `\Trash` and `\Junk` map to INBOX, SENT, DRAFT,
  TRASH and SPAM. Any other folder becomes a user label named `folder:<name>`,
  so a folder called like a system label keeps its own label.
- A listing without INBOX is refused (`ErrIMAPListing`) and deletes nothing. A
  folder absent from the listing has its entries removed at the end of a complete
  pass, and its state is dropped once every removal has succeeded. A pass that
  fails, skips a folder name or stops on its budget keeps them.
- A message is identified by its folder, its UIDVALIDITY and its UID. A copy in
  another folder is a separate entry. A move made by this client keeps the
  identity when the server answers with COPYUID: each folder read applies the
  journal first, so the entry is at the arrival UID before that folder is
  compared with the server. The journal is applied at the next folder read, in the
  same pass if one remains. A move that lands after the arrival folder has applied
  the journal, and before that folder is read, gets a provisional identity from the
  copy read in that interval. The journal replaces it, and the provisional copy is
  removed when the arrival folder is read in full. Whatever was set on the
  provisional copy during that interval is lost with it: the origin message's state
  is kept. A move made by another client, or one without COPYUID, appears as a
  removal plus an addition, which is a new identity: rules see the moved message as new,
  and a snooze or a label set locally on the old identity does not follow it.
  A reminder lost that way, or because the message was deleted elsewhere, raises an
  operator notice that gives its date. A move to the trash or the spam by another client
  raises it too: a pass sees the message leave before it knows where it went.
- A rule never runs on a provisional copy, nor on an entry kept from an older UIDVALIDITY:
  it waits for the entry that has its place on the server. A rule that already ran on the
  origin message therefore does not run again after a move made by this client.
- Exclusion is decided on the headers, fetched with `BODY.PEEK` after `EXAMINE`,
  before the body is downloaded. When the header is cut at 64 KiB, the address
  fields (From, Sender, Reply-To, To, Cc, Bcc) are fetched instead. If they are
  missing or cut, the message is excluded: the check fails closed. Reading never
  sets `\Seen`. A message whose body the server does not return is skipped and
  not stored.
- A snoozed message whose domain is excluded afterwards leaves the store, but its
  place on the server is kept until its date. It then goes back to the inbox, unread,
  as on Gmail, and is still never stored. Its headers are checked again at each pass
  until then.
- Windows are read newest first, and the budget of 5000 examined messages is
  shared across folders. Flags are refreshed with CONDSTORE (`CHANGEDSINCE`)
  when the server has it. A MODSEQ that goes backwards refreshes every flag.
- A pass is bounded to 200 messages or 16 MiB and resumes from `imap.json`.
  Deletions happen only after a complete SEARCH. A new UIDVALIDITY re-reads the
  folder, and the old entries go only once that re-read is complete. A folder that
  does not fit in the remaining budget of examined messages is not complete: its old
  entries stay next to the re-read ones, until a pass covers the whole folder. When
  the folder never fits (above 5000 messages, or read after folders that use up the
  budget), they stay until the storage limit evicts them, oldest first. Meanwhile an
  old entry keeps the flags it had. A starred message is never evicted, so an old
  entry that was starred stays until a pass covers the whole folder.
- A successful pass ends with LOGOUT. The handshake may take 30 seconds and each
  command 2 minutes; a silent server is reported as a network error.
- A server cannot exhaust memory: responses are capped per command in bytes
  (64 MiB), lines (65536), values (1048576) and nesting depth (16), and a
  quoted string is capped at 64 KiB.
- MIME: multipart, base64 and quoted-printable, charsets, RFC 2231 and RFC 2047
  file names, with bounds on depth, part count and size. A message that cannot
  be read is kept with its headers and marked `truncated`.

Writes:
- Marking read and starred sets `\Seen` and `\Flagged` on the server with
  `UID STORE`. Archive, trash, spam and back to the inbox move the message: with
  `UID MOVE` when the server offers MOVE, or with `UID COPY`, `\Deleted` and
  `UID EXPUNGE` when it offers UIDPLUS. A server that offers neither refuses the
  move (`ErrIMAPNoMove`). Archiving moves only what is in INBOX, and a message
  already in the target folder stays there. When the server answers a move or a
  copy with COPYUID, the writer records the arrival (folder, UIDVALIDITY, UID) in
  `imap_moves.json`, message by message and under the box lock, as soon as the
  server confirms it. It never writes `imap.json`. A write sent before the next
  pass finds the message at its arrival, read from that journal. Without COPYUID
  nothing is recorded: the move is done, the message keeps its old UID until a
  sync sees it removed and added, and a write before that sync targets the old
  UID, which the server never reuses within the same UIDVALIDITY, so it reaches no
  other message. A journal that cannot be read refuses the writes and the pass
  with `ErrIMAPMoves`, and nothing is written or deleted.
- Each folder read applies the journal before it reads that folder's state. The
  pass then saves the state and removes only the entries it applied, so applying
  an entry twice gives the same state. The journal keeps one entry per identity:
  a new entry replaces the older one, and a replacement written during the pass
  survives. An entry whose UIDVALIDITY differs from the one of its arrival folder
  is dropped. When the arrival UID already holds another identity, the move is
  applied only if both local messages have the same non-empty Message-ID. Any
  other case abandons the move before any change, so the move becomes a removal
  plus an addition, and a disk read error is returned. Outside such collisions,
  COPYUID is trusted. One accepted case remains: a COPYUID that names a UID held by
  a live message with the same Message-ID. The resident message's identity is then
  dropped locally, with its local state (snooze, labels, rules seen), the moved copy
  takes the UID the server reported, and the other server UID is read as a new
  message. After two passes both server UIDs have a readable local entry, and the
  resident's local state is lost.
- Before the first write, every folder where the change sets a flag or that a
  message leaves is selected read-write in the same session. Nothing at all is
  written when one of them opens read only (`ErrIMAPFolderReadOnly`), has
  another UIDVALIDITY than at the last sync (`ErrIMAPValidity`) or does not keep
  a flag to write in PERMANENTFLAGS (`ErrIMAPFlagNotKept`), or when a special
  folder is missing on the server, which the error names. A target folder whose
  name holds a line break or a NUL is refused too (`ErrIMAPFolderName`): no
  command ever carries one.
- A command the server answers with NO or BAD changes nothing, and the local label
  is kept. A connection cut after a command was sent is an unknown outcome: it is
  reported as such and never replayed silently.
- Keywords: an IMAP keyword read on a message (a flag that is neither `\` nor `$`)
  is a label of the box, `keyword:<name>`, in lower case as the client reads flags.
  Adding or removing it sets or clears the flag with `UID STORE`. A folder whose
  PERMANENTFLAGS do not keep the flag is refused before any command (`ErrIMAPFlagNotKept`),
  and a name that is not an IMAP atom is refused before any command (`ErrIMAPKeyword`).
  A rule whose action sets a `folder:` label is refused when it is registered
  (`ErrIMAPNoLabel`), before anything is stored.
- A snooze archives the message, as a move out of the inbox does, and keeps its return
  date locally by identity. It needs UIDPLUS: without it the snooze is refused before any
  change (`ErrIMAPNoSnooze`). If the server moves the message without reporting its new
  place, the message is moved but its return date cannot follow it: the operation fails
  with `ErrIMAPSnoozeUntracked` and the archive folder must be checked by hand. Only the
  message that moved loses its date: the other messages of the same operation keep theirs.
  When the date comes, the message returns to the inbox and unread, by the same kind of move.
- A pass opens its write connection only when a rule or a due snooze has something to
  write, and keeps it for the rest of the pass. A failed connection is not dialled again
  in that pass. A read outage (network, login, certificate) stops the pass before any
  rule or release runs. A failure on one folder alone does not stop the rules. A login
  refusal, a certificate error or a write connection that cannot open stops the rules and
  the releases of that pass, and is reported once.
- Refused before any network call: sends when `smtp_host` is not given (`ErrIMAPReadOnly`).
  Drafts are local, so they are written as on Gmail.

Peer-address search is refused with `ErrIMAPSearch`. The own address is the
`address` setting, so no state file is read.

Credentials: a non-ASCII user is refused by the settings before any connection,
and a non-ASCII password before LOGIN (`ErrIMAPNonASCII`). LOGIN also refuses CR, LF and NUL in the user
or the password (`ErrIMAPSetting`). The same rule holds for AUTH PLAIN on SMTP, and
no server text is copied into a login error.

## Encoded headers

The headers of a message are decoded once, when the message is stored. The
Subject, the attachment file names and the display names of From, Sender,
Reply-To, To, Cc and Bcc are read as RFC 2047 encoded words, so `mail ls`,
search, rules and replies all see the decoded text.

- Q and B encoded words are decoded in every charset of the WHATWG encoding
  standard: UTF-8, ISO-8859-x, windows-125x, ISO-2022-JP, Shift_JIS, GB18030,
  Big5, EUC-KR, KOI8. An encoded word in an unknown charset, or with bytes its
  charset does not define, is kept as it was written.
- Adjacent encoded words form one text: a multibyte character cut between two
  words is decoded whole. If one word cannot be decoded, or the decoded text is
  not valid UTF-8 or holds a control character, the whole run is kept exactly
  as it was written, spaces included.
- A display name follows the same rule as the Subject, after the header is cut
  into addresses, even when the sender put the encoded word between quotes.
- A display name that holds special characters, a run kept encoded or repeated
  spaces is stored as a quoted string, so it cannot add or hide a recipient and
  is never decoded a second time. A display name written with a raw control
  character is dropped and only the address is kept.
- The local part of an address is quoted when it needs quotes, so the stored
  address reads back as the same address: a forged `"x@shop.example, y"@bank.example`
  stays one address.
- An address header that the parser refuses, or that holds the reserved
  character U+FDD0, is kept as raw text.
- Address headers are stored in canonical form: `<a@b>` is stored as `a@b`,
  and a group such as `Team: a@x;` is stored as the plain list `a@x`.
- Attachment file names are not decoded as RFC 2231: the Gmail API already
  returns the decoded `filename`.
- Exclusions are decided on the addresses of the raw header, before it is
  stored, and never on the names.
- When you reply, a decoded Subject that looks like an encoded word is encoded
  again, so the recipient reads the same text. A Subject that could not be
  decoded is sent untouched, for the recipient to decode.

## Folders, states and writes

`mail ls --folder` lists one folder: `inbox` (the default), `starred`,
`snoozed`, `sent`, `drafts`, `archive`, `trash`, `spam`, `all`, or the name of a
label. Each line carries the states of the message: `unread`, `starred`,
`snoozed`, `inbox`, `archived`, `trashed`, `spam`, `sent` or `draft`.
`mail folders` gives the number of messages and of unread messages in each
folder. Excluded domains are never counted.

The writes change Gmail first and the local copy second. Each one names its
folder, which must hold every listed message, and takes up to 100 message
identifiers:

- `mail mark` sets `read`, `unread`, `starred` or `unstarred`.
- `mail label` adds or removes an existing label, by identifier or name.
- `mail move` sends messages to `inbox`, `archive`, `trash` or `spam`.
- `mail snooze` takes messages out of the inbox until an RFC 3339 instant in
  the future.

A call is refused before any remote write when an identifier is unknown, excluded,
or outside the folder, or when the call names no message or more than 100.
A refusal by Gmail (4xx) changes nothing locally and never reports the write as
unsent, because the request reached the service: a 401 is an expired sign-in, a
403 for a missing permission is a forbidden connector, and a 403 for a quota is
throttled like a 429. The response body never appears in the error. A write is
sent once more only when Gmail gives no clear answer and the write is
idempotent, which every label change is; a write that is not idempotent is
never sent twice.

Snoozed messages and their dates are kept only in `snoozes.json`, outside the
message files, and every read and write of that file happens under the mailbox
guard. A file that cannot be read is a visible error that names no byte of it,
and it is never replaced by an empty one. While it is unreadable, `ls`, `read`
and `folders` report that error, `snooze` and any move to or from the snoozed
folder are refused before the first remote call, and removing or storing a
message still works. A message put back in the inbox by hand leaves its snooze.
The date is dropped only once Gmail says that the message is in the inbox now: a
history event can be older than the snooze, so it never drops a date by itself.

Local files are read and written only inside the storage folder. Every read,
write, rename and removal of a stored file goes through a root confined to that
folder, so a symbolic link that points outside it is refused. Removing the
account deletes the whole folder. A folder that already exists with wider permissions
is tightened to `0700` before a write. Each file is written to a temporary file
that is flushed, closed and then renamed over the old one, and the folder is
flushed after the rename. A failure before the rename removes the temporary file
and leaves the old file intact. A failure while flushing the folder happens after
the rename: the error is returned and the new file stays in place. A read creates
and tightens nothing. On Windows the folder flush and the permissions do not apply.

Snooze and release run in the order below, so that a stop at any step leaves a
state that the next pass can finish.

Snooze:

| Step | If the process stops here | Gmail |
|---|---|---|
| 1. The dates of the batch are written in one file write | Dates set and the message is listed as snoozed. The next pass finds INBOX still there and drops the date | Unchanged |
| 2. batchModify removes INBOX | Dates set. The next pass keeps the date if INBOX left, and drops it otherwise | INBOX removed, if the request was applied |
| 3a. Gmail refuses (4xx), or no connection is made | Prior dates restored | Unchanged |
| 3b. No clear answer (3xx, 5xx, connection lost once made) | Dates confirmed and error returned. The next pass asks Gmail for the labels of the message: the date stays if INBOX left, and is dropped if INBOX is still there | Unknown: INBOX may be removed |
| 4. Success | Local labels applied and dates confirmed | INBOX removed |

Release:

| Step | If the process stops here | Gmail |
|---|---|---|
| 1. Due dates are listed under the guard | Nothing changed | Unchanged |
| 2. Decision under the guard: the date is dropped when the operator put the message in the trash or in spam. A message that is stale, excluded since or no longer stored is still released, so its reminder is never lost | Nothing changed | Unchanged |
| 3. batchModify adds INBOX and UNREAD | Date and local snooze still there; a failed release keeps the date and the next pass retries it | INBOX and UNREAD added, if applied |
| 4. The local message is updated and the date forgotten, under the guard | Local message back in the inbox. A 404 at step 3 forgets the date | Same as step 3 |

The remote writes of a mailbox run one at a time, from the check of the folder to
the local update, releases included. A write asked while a release is in flight
waits for it, then applies to the state it left, so the last decision wins. A
write that gives up waiting is reported as unsent.

One loss remains possible: Gmail applied the snooze, the local write that
confirms it fails (a full disk), and a check that read Gmail after the date was
set, while the message was still in the inbox, had already dropped the date. The
call then answers an error, and the message stays archived without a date.

Writes and remote-derived changes share a lock per mailbox, held only while the
local files are written and never across a network call. A remote answer read
before a local write does not overwrite that write: the message is verified
again by the next pass.

The Gmail kind asks for the `gmail.modify` scope, which replaces `gmail.readonly`.
Sending goes through `mail send` and `mail schedule`, described in the Sending
section after the drafts.

## Drafts

Drafts are local. They are written to the store and are never synced with
Gmail; a draft leaves the store only through `mail send` or `mail schedule`
(see Sending below). A draft lives in `drafts/<id>.json` and its attachments in
`drafts/<id>.files/`, outside the messages, so sync, eviction and the index
rebuild never read or remove them. Forget removes them with the instance.

- `mail draft` writes a draft in the `drafts` folder. Without `--id` it creates
  one and returns its identifier. With `--id` it replaces the fields given, and
  the draft must exist. With `--reply <id>` it fills To (the reply-to address,
  else the sender), Subject (with a `Re:` prefix), In-Reply-To and References
  from the message. Fields given explicitly win over the reply defaults.
  Replying to a message under an excluded domain is refused as if the message
  were absent.
- `--all` copies the other recipients of the replied message into Cc, without
  the mailbox's own address. It takes the value `true` only and needs `--reply`.
  A message whose recipient lists were cut when stored is never copied partly:
  a reply to it is refused unless `--to` is given, and `--all` is refused unless
  `--cc` is given too.
- Without `From`, the draft is written from the mailbox's own address. The
  address comes from the Gmail profile saved by the last sync, so a draft
  written before the first sync has no sender.
- `mail drafts` lists at most 200 drafts, newest first, each with all its
  recipients, hidden ones included, and says so when the list is cut. A draft whose file cannot be read is named in the listing and
  kept as it is. `mail draft-read` reads one.
- `mail attach` copies a file of the worktree into a draft: 25 MiB at most, 20
  attachments per draft at most. The name must be a plain file name, without a
  path, a leading dot or a control character. An invalid name is refused, never
  rewritten. The file is copied outside the mailbox lock, then stored under an
  internal name; attaching a name already present replaces its content, and the
  old content stays readable until the new one is saved. `mail detach` removes
  the attachment from the draft; its file is removed by the next write of that
  draft. `mail discard` removes the attachments, then the draft, including an
  unreadable draft. If it stops halfway, the draft stays and can be discarded
  again, but some of its attachments may be gone: the error does not claim that
  nothing changed, unlike the refusals made before the removal.
- `mail check` lists warnings and corrects nothing:
  - no recipient, empty subject;
  - a body that announces an attachment (French or English, whole words, in
    Unicode-normalised text, outside quoted lines and below a `--` signature
    line) with none attached;
  - recipients whose domain differs from the mailbox's own domain, listed by
    address; when the mailbox address is not known yet, `own_address_unknown`
    is reported instead;
  - a linked repository on github.com, gitlab.com or codeberg.org that is
    private, missing or could not be checked.

Repository links are read from the subject and the unquoted body, over `https`
or plain `http`; both are probed over `https` only, on the bare host. A trailing
`.` or `.git` is removed. On GitLab, nested groups are kept and the route is cut
at `/-/` only: an old link without it, such as `/tree/main`, cannot be told from
a group and may be reported as private or missing. On GitHub and Codeberg the
first two path segments are the repository; reserved GitHub pages such as
`settings` or `orgs` are not repositories. Each repository is checked with an
anonymous HEAD request, all in parallel under one 5 second deadline, and no
redirect is followed. At most five repositories per draft are probed; the others
are reported as unverified without a request. A 401, 403 or 404 is private; a redirect to a sign-in page on the same
host is private, whatever the forge; any other answer, or a failed request, is
unverified. The warning names the repository with its host.

Forge answers are taken from the public documentation, not from a live account.
GitHub documents a 404 for an unauthenticated request to a private repository.
The GitLab sign-in redirect comes from reports, not from the official
documentation. The Codeberg (Forgejo) answers are assumed by analogy and not
verified.

Input is refused when an address, subject or file name holds a control
character (including CR and LF), when an address is not valid, when a field
exceeds the limits above (the error names the field), when a reply reference
is not a message identifier between angle brackets, or when the body exceeds
its limit.

A draft with a sender or recipient under an excluded domain is hidden from every
read and check and cannot be written, but it can still be discarded. A draft
that cannot be read is never replaced or downloaded again: the operations on it
return an error and its file stays as it is, except `mail discard`, which
removes it.

### Free slots in a draft

`mail slots` appends the free periods of a calendar to the body of a draft. It
reads the calendar named by the `calendar` setting, a calendar connector that
offers free slots. Arguments: `--id`, `--from` and `--to` (RFC 3339, a window of
31 days at most), `--zone` (an IANA zone, UTC by default), `--minutes` (the
shortest slot, in minutes, from 1 to 1440) and `--limit` (5 by default, 50 at
most). Each slot is one line such as `- 2026-01-05 14:00 → 18:00 (Europe/Paris)`;
a slot that crosses midnight shows both dates. The body is kept as it is and the
lines follow it after a blank line. With no free slot the draft is unchanged and
the reply says so.

The call is refused in this order, and a refusal writes nothing:

1. the draft named by `--id` exists, is not behind an excluded domain and is not
   queued to leave; the agenda is not read for an unknown or queued draft;
2. `--from`, `--to`, `--zone`, `--minutes` and `--limit` are valid, and the
   window is 31 days at most;
3. the agenda lists all its occupations in the window; when it lists too many,
   the call is refused rather than guessing;
4. the calendar setting is declared, the calendar connector is present, offers
   free slots and is allowed to read its calendars; a calendar that cannot be
   read is refused with its reason, and a cancelled or expired call is returned
   as such, never as an unavailable calendar;
5. the body with the new lines still fits its limit.

Each occupation of the agenda in the window blocks one minute from its start,
since the agenda gives only that start. A slot can therefore overlap an
occupation that lasts longer than that minute. The occupation titles never reach
the draft or the reply. The reply carries `partial` when a calendar was refused or
unreadable, since a slot may then be taken in the calendar left out, and the time
of the earlier reading when the answer does not come from this call.

The operation writes the draft only and never sends it. An agent able to write
drafts in that mailbox sees the free periods of the chosen calendar.

## Sending

`mail send` and `mail schedule` are the only operations that send mail. Both
queue a draft, and the departure is made through the Gmail API
(`users.messages.send`, through its multipart upload endpoint, with the raw
message in a `message/rfc822` part). A departure needs an access token: without
one, the message stays queued and the sync reports the error. The API documentation is at
https://developers.google.com/workspace/gmail/api/reference/rest/v1/users.messages/send
and the message format at https://www.rfc-editor.org/rfc/rfc5322.

- `mail send --id <draft> [--accept <codes>]` queues the draft. Before queuing,
  the draft's check alerts are read; every alert must be listed in `--accept`,
  as comma-separated codes such as `external_recipient,empty_subject`. Otherwise
  the send is refused and the error names the codes only, never the addresses,
  the subject or the body. An unknown code is refused.
- The queued message leaves 10 seconds later. `mail cancel --id <draft>` brings
  it back to the drafts during those 10 seconds, and the draft is then
  unchanged.
- `mail schedule --id <draft> --until <instant>` queues the draft for an RFC
  3339 instant in the future. It leaves 10 seconds after that instant and can be
  cancelled until then. A message whose instant passed while the daemon was
  stopped leaves if it is less than one hour late; otherwise it returns to the drafts and an operator notice says
  so, and nothing is sent.
- `mail cancel` after the message has started to leave is refused with an
  error. `mail outbox` lists at most 200 messages with their identifiers, states
  (queued, sending, sent, uncertain, blocked, unreadable or returning to the
  draft), instants, recipients (To, Cc and Bcc) and subjects, and says so when
  the list is cut. A blocked message, whose draft names an excluded domain,
  shows its identifier and state only.
- A message that returns to the drafts (cancelled, refused, late, or resolved as
  `draft`) goes through a `returning` state: its draft is written back first,
  then its operator notice is raised, then its record is removed. A failure in
  between is reported, and the next pass or the next write on that draft
  completes the return. A returning message is never sent.
- Due messages leave before each sync, then between the phases and between the
  pages of a Gmail pass. A single long page delays them until it ends.
- A departure failure never stops the Gmail pass nor the other messages. The same
  failure is reported at most once every five minutes.
- `mail resolve --id <message> --as sent|draft` settles an uncertain message
  once its outcome has been checked by hand. `sent` removes the message and its
  attachments; `draft` returns the draft with its attachments. Any other state
  is refused. A message whose stored content cannot be read can only be settled
  as `sent`. It is an administration operation, reserved to the operator.
- A queued draft is no longer a draft: `mail discard` is refused until the
  message is cancelled, and a second `mail send` is refused because the draft
  no longer exists. Attachments stay in the draft's files until the message has
  left.

The message carries From, To, Cc, Subject (RFC 2047 when it is not
ASCII), Date, a Message-ID and the reply headers. A reply keeps its thread: the
upload names the `threadId` of the replied message, and a plain draft names
none. Its body is UTF-8 text in quoted-printable, or a `multipart/mixed` with base64 attachments. Cc is written
as a header. Bcc is written as a header only in the copy sent to Gmail, because
the send method takes its recipients from the To, Cc and Bcc headers of the
message (https://developers.google.com/workspace/gmail/api/v1/reference/users/messages/send).
Google does not document whether the delivered copy keeps its Bcc header; this
is not verified here. Header values are checked for CR and LF before the message
is built. Long headers are folded at their blanks to 998 bytes per line; a
header without a blank to fold at is refused before the message is queued.

A message is sent once. The request is made a single time and the connector
never retries it. Redirects are never followed. A refusal (any HTTP 4xx answer,
a rate limit included) returns the message to the drafts with an operator
notice. A connection that was never made, or a missing access token, keeps the
message queued, and its next attempt waits the remote interval of five minutes.
Any other failure, such as a 3xx or 5xx answer, or a connection lost once it
was made, leaves the message `uncertain`:
it is never sent again, the operator is warned through the host notice until
the notice is acknowledged, and the sent folder must be checked by hand. A 2xx
answer counts as sent, even when its body cannot be read. The access token and
the message content never appear in an error, a notice or a log.

A message whose draft names a domain excluded by the `exclude` setting is
blocked when it is about to leave, even if the exclusion was added after it was
queued; a blocked message stays in the outbox until it is cancelled.

Every send uses the multipart upload endpoint
(`/upload/gmail/v1/users/me/messages/send?uploadType=multipart`), whatever the
size of the message. A raw message above 35 MiB (36 700 160 bytes) is refused
before it is queued, and the error names its size and the limit. That limit is
the `users.messages.send.mediaUpload.maxSize` of the discovery document
(https://gmail.googleapis.com/$discovery/rest?version=v1).

## Files sent as links

A file can leave as a link to a drive instead of as an attachment. The `drive`
setting names a drive connector, on `gmail` and `imap` kinds. The drive is
declared as a peer next to the `calendar` setting, and it is read only through
the `driveapi` interface, never its root module.

- `mail attach --id <draft> --name <name> --file <path> --as link` copies the
  file into the draft as usual, marked as a link. Nothing leaves the machine:
  attaching only writes the draft. `mail detach`, `mail discard`, `mail
  draft-read` and `mail check` treat the file as a link and show it as one.
  Without `--as` the file is an attachment. Any other value is refused.
- `mail check` warns that a link gives read access to the file to the recipients
  of To and Cc, and names their addresses. `mail send` and `mail schedule` need
  that warning accepted with `--accept link_access`.
- A draft with a link and a recipient in Bcc is refused by `send` and `schedule`
  with a typed error: the list of people holding access would reveal the Bcc. So is a
  draft with a link when the `drive` setting is empty.
- The size limit of a linked file is the size of an attachment, 25 MiB. The
  copy is kept locally, so the same limit applies; a link does not count in the
  size of the sent message.

At departure, after the send was accepted and the ten seconds of cancellation
passed, each linked file goes through three steps, recorded in the outbox before
each drive call:

1. the file is deposited at the root of the offered folder of the drive
   (`driveapi.OfferedFolder()`), under its name with a short suffix before the
   extension (`rapport.pdf` becomes `rapport-9a1f2c3b.pdf`), so a deposit never
   overwrites a file and a new try never meets the file of an earlier one;
2. read access is given to the real recipients of To and Cc, through the sharing
   interface of the drive;
3. one line `name : link` is added at the end of the sent body, and the message
   is sent. The draft keeps its body; the link appears only in the sent message,
   its copy in the Sent folder, and the outbox record.

A link is accepted only when it is `https` on one line; anything else is refused
before it enters a body. A drive that cannot share is recognised before any deposit
by the absence of the sharing interface, and the draft comes back with a notice
saying the drive cannot share, nothing deposited. `driveapi.ErrSharingUnsupported`
at share time is refused the same way, with the file left on the drive.

Every failure returns the message to the drafts and takes back the access given
so far (`Unshare`), whatever the cause: a refused deposit or share, a refusal of
the send, a cancelled or late message, an uncertain send settled to the draft by
`mail resolve`, or a message that cannot be built. The take back happens outside
the locks of the drafts and the outbox, and it runs in the return path: a stop
between the return and the take back is finished by the next pass.

- A deposit or a share whose outcome is unknown is never replayed. The message
  returns to the drafts with a notice naming the file as it is on the drive; the
  requested addresses are taken back, including any address that already had
  access given by hand. The drive never deletes a file, so a deposited file may
  remain on the drive with no access given.
- A deposit error is an unknown outcome unless the drive says the file was not
  sent (it wraps `connector.ErrUnsent`).
- A message found in the sending state after a stop is uncertain only when every
  link was shared; before that, no mail left, and the message returns to the
  drafts with the unknown drive outcome notice.
- A transient send failure after a share reuses the saved link: the next attempt
  makes no new deposit and no new share.
- If a take back fails, the return still completes, and a separate notice names
  the files on the drive and the addresses that keep access, so the operator can
  take it back on the drive.
- A recipient in an excluded domain blocks the departure before any deposit.
  When the domain is excluded after a share, the message is blocked and the access is
  taken back at once; a take back that fails is notified, then tried at each pass.
- With two links, a failure on the second takes back the access of the first.

Google Drive is the only drive that gives read access to named addresses. The
`driveapi` sharing interface is implemented by Google Drive only from drive
v0.8.0; other drives give the deposit interface alone and are refused before any
deposit.

## Send-as aliases

Each sync pass reads the send-as addresses of the mailbox
(`users.settings.sendAs.list`, https://developers.google.com/workspace/gmail/api/reference/rest/v1/users.settings.sendAs/list)
and keeps five fields only: the address, the display name, whether it is the
primary address, whether it is the default one, and its verification status. The
method is covered by the `gmail.modify` scope the connector already requests; the
reference lists it among the scopes accepted for this method. The list is stored in
`aliases.json`. Its read is one request of the pass budget. When it fails, the
stored list is kept and the error is part of the pass result. The messages are
still synchronised, except when the failure stops any pass: a rate limit (429),
an expired sign-in, a spent budget or a cancelled pass.

- `mail aliases` lists the addresses a draft may be sent from. Those under an
  excluded domain are hidden. The exclusion looks at the address, not at the
  display name, which is a setting of the mailbox owner. An alias that is not
  verified is listed and marked as such, and cannot be chosen.
- A draft with no From takes the default alias when one is verified and marked as
  default, and the mailbox address otherwise.
- A From given to `mail draft` must be the mailbox address or a verified alias.
  Any other address is refused with a typed error, and so is an alias under an
  excluded domain. Only the address you give is used: the display name is the one
  Gmail holds for it, or none.
- A reply takes as its From the first address among the From, To, Cc and Bcc of
  the message that is the mailbox or one of its verified aliases. The
  Delivered-To header is not stored, so a message received only through it is
  answered from the default sender. Reply addresses never include the mailbox nor
  its aliases: a reply to a message you sent goes to its recipients, and a reply
  to a message sent to yourself alone has no recipient until you give one.
- Before a message leaves from an alias, the alias list is read again, outside
  the pass budget. When the alias is no longer verified, nothing is sent: the
  message returns to the drafts with the refusal notice. A failed read keeps the
  message queued and retries it at the next attempt. A message that leaves from
  the mailbox address needs no such read. Writing a draft does need the stored
  list, whatever its From: an unreadable `aliases.json` refuses the draft until
  the next pass writes the file again.
- For the external-recipient alert, a recipient is internal only when its domain
  is both the mailbox domain and the From domain. A message sent from an alias on
  another domain therefore flags every recipient as external, because no domain is
  shared by the mailbox and the alias.

## Local search

The `search` operation looks through the synced messages on this machine and
makes no network call. Its words must all appear in the subject, the addresses,
the body or an attachment name. A word matches anywhere, even inside a longer
one: `port` finds `rapport`. Case, accents and the nonspacing combining marks of
every script are ignored, in quoted expressions too: the quotes keep the words
together and in order. A query holds at most 256 bytes and 8 words, and an
unclosed quote is refused, as is a search with neither a word nor a filter.

There is no word index: each search reads the message files, newest first, on
at most 8 readers, and stops soon after its limit is reached.

The filters are `from`, `to`, `unread`, `attachment`, `folder`, `since` and
`until`. `folder` defaults to `all`, unlike `ls`, which defaults to `inbox`.
`since` is included and `until` is excluded. A date is RFC 3339 or a day read
as midnight UTC, so a plain date is taken in UTC. The `limit` option takes 1 to
200 and defaults to 50. Results are newest first, each with an excerpt around
its first match in the body or the subject, and the output says when the
results were cut.

Excluded messages are never searched or counted: the search answers as if they
were not stored. A stored message that is missing or malformed is skipped
without failing the search. A message that cannot be read because of a disk
error is skipped only when its index entry says it is excluded. Otherwise the
search fails and names the message, because its answer would be incomplete,
unless the limit was already passed by newer results.

When the index must be rebuilt, the store reads every message before it can
tell which ones are excluded. A disk error on any of them, excluded ones
included, then fails the operation and names the message.

## Local storage

Messages are kept as one JSON file per message, written through a temporary file
that is flushed to disk before it replaces the previous one. The index is a
cache: it is reused only when each file still has the size and modification
time recorded in it, and it is rebuilt from the files otherwise. Reads never
write to the store.

The library keeps at most 5000 unstarred messages. The oldest unstarred messages
are evicted first. Starred messages are never evicted, so a library with many
starred messages can hold more than 5000 messages.

A malformed message file is hidden from the listings and reading it
returns an error that names the message. The next sync downloads it again. A
labels file that cannot be read is treated as absent and written again by the
next pass, and no byte of it appears in an error.

Exclusions are applied to the store after every pass, including a pass that
failed: a message whose sender or recipient falls under a domain added to the
exclusions is removed from disk even when the pass that noticed it did not
complete.

A stored message holds its headers (sender, recipients including Bcc, subject,
Message-ID, In-Reply-To, References, date), its labels, a snippet and a text
body. The body is the `text/plain` part, or the text of the `text/html` part
with `script`, `style`, `head` and `template` skipped. The HTML is read as a
token stream, so deeply nested markup does not exhaust the stack. Attachments
are kept as metadata only (part identifier, name, type and size): their content
is never stored or downloaded.

A message whose Bcc, sender or recipient is under an excluded domain is never
added to the store, and one stored before the exclusion leaves it at the end of
the next pass. No read operation renders either. Domain names are compared in their
ASCII form, so an internationalised domain and its punycode form match.

Stored address headers are cut at 1 KiB, but the domains they name are recorded
before the cut, so an exclusion added later still matches the last recipient of
a long list. A message that names more than 500 domains, or a domain longer than
253 bytes, has an incomplete record: it is treated as excluded as soon as the
instance excludes any domain.

## Rules

A rule has a name, conditions and actions. When a newly arrived message matches
the conditions, the daemon applies the actions. The conditions use the same
local search as `search` (`query`, `from`, `to`, `unread`, `attachment`,
`since`, `until`, but not `folder`): they match the messages stored on this
machine, not a Gmail query. A rule without conditions is refused.

The operations are `rule-set`, `rules`, `rule-test` and `rule-remove`, and
`ls` takes a `group` option that lists the messages a rule touched. This call
creates a rule that stars the messages about a parcel:

    rule-set name=shop query=Colis actions=star

Actions are comma-separated: `star`, `unstar`, `read`, `unread`, `archive`,
`trash`, `label:<name>`, `unlabel:<name>`, `project:<name>`, `group:<name>` and
`file-pdf`, the last three described under Local actions and PDFs. A rule acts only on your own
labels. System labels such as `INBOX`, `SPAM` or `TRASH` are refused, both when
the rule is set and when it applies. `archive` and `trash` are the actions that
move a message. A label whose name contains a comma is refused, because the
comma separates the actions.

Rules apply in the order they were created, and editing a rule keeps its place.
A rule applies once to each message. A message only triggers rules when it has
arrived: drafts, sent mail outside the inbox, spam and trash are never matched.
The date compared with a rule's creation is the arrival date (`internalDate`),
not the header date, so a rule never applies to mail that arrived before it.

When two rules ask for different moves, the first move in order wins and the
other move is dropped; the other actions of both rules are kept. A message
therefore gets one destination at most.

If a label is deleted, the actions that use it are skipped for the messages
concerned and are not replayed later. Excluded messages are neither matched
nor shown by `rule-test`. Removing a rule removes its marks from the messages,
so a new rule with the same name inherits nothing.

Rules run right after the history step of each sync pass, before the listing
and verification steps. Each batch of messages is written in three steps:

1. The messages are marked as handled in the local library.
2. The batch goes to Gmail.
3. On success the labels are written locally. On a refusal the marks of that
   batch are removed, so the next pass tries again. When the outcome is
   unknown, the marks stay and the operator is warned.

If the local write of step 3 fails after Gmail accepted the batch, the marks
stay: the rule is not replayed, and the local labels catch up with the history
of the next pass. If the process stops between steps 1 and 2, the rule is not
applied to that batch. This is deliberate: a rule may then miss a message, but
it never applies twice. If the marks of a refused batch cannot be removed, they
stay and the rule is not applied to those messages.

The outcome is unknown when an attempt gets a 3xx or 5xx answer, or loses its
connection once it was made, and the retries do not end in a success: Gmail may
have applied the batch. That batch is not sent again: a later pass could
otherwise undo what you changed in Gmail in the meantime. An operator notice
names the rules, the number of messages and the first ten message identifiers,
so you can check them by hand. A connection that was never made counts as a
refusal.

A refused batch does not stop the others: its errors are joined into the result
of the pass. Four answers stop the whole pass right after the rules, and the
pass returns its error: a rate limit (429) on a rule batch, an expired sign-in,
the request budget of the pass being spent, and a cancelled sync. A forbidden
answer (403) or a server error on a rule batch stops only the rules; the reads
of the pass still run. Except after an unknown outcome, the affected messages
stay pending for the next pass. A rule removed while a pass is running may still
be applied by that pass.
Rules follow the Gmail passes, at most one every 5 minutes, with no extra
spacing. Due messages leave before the rules, never between two batches of the
same rules step, and again after them when the pass goes on.

Local storage is bounded by the capacity of the mailbox. When messages are
evicted, the latest date of the evicted messages is kept in
`rules_horizon.json`, the horizon. A message dated at or before the horizon
that comes back later is treated as already handled: no rule applies to it.
The same holds for a message that arrives late with a date before the horizon:
no rule triggers and no warning is given. The trade-off is that a rule would
not apply to an old message imported after the horizon has moved past it.

While `rules_horizon.json` is unreadable, eviction keeps every message, so the
storage bound is not held, and the sync reports the error on every Gmail pass. To
restore the bound, delete `rules_horizon.json`. Deleting it resets the horizon
to zero, so an old message that comes back afterwards may then match a rule.

Two local files are never allowed to stop mail. A corrupt `rules.json` is
reported by the sync and no rule applies, but messages still arrive. A corrupt
horizon closes the arriving messages (no rule applies to them) and is reported
while the mailbox has rules. A message whose stored copy is unreadable is
fetched again and treated as handled, so no rule replays on it.

### Local actions and PDFs

`project:<name>` links the message to a project, as the `link` operation does with the
type `project`. `group:<name>` files the message in a local group: a name is 1 to 64
bytes, with no space at its edges, no control or invisible character, and no comma.
`file-pdf` deposits each PDF of the message on the drive named by the `drive` setting,
in its offered folder, under the unique name that `attach --as link` gives a file, and
links the message to that file with a `drive` link. A part is a PDF when its declared type
is `application/pdf` and its content begins with `%PDF-`. `rule-set` refuses `file-pdf`
while no drive is set. No rule shares a file or sends a message.

Each local action applies once to each message, even when the mail server refuses the labels
of the same rule and they are tried again. The message is marked before its local actions
run. When the mark cannot be written, none of them runs and the next pass may try them. When
the sync stops before they are all recorded as done, some may be missing: the next pass runs
none of them again. An action that fails after the mark is not tried again. In each case the
operator gets the notice of the rule, which asks to check. A group, a link and a PDF record
are each kept once, so running the action again changes nothing, and removing a rule undoes
none of them.

A PDF is deposited on the passes that follow the rule, at most 5 files and 50 MiB per
pass; the rest waits for the next pass. Its record is written before the drive is called.
A drive that refuses before the file leaves puts the PDF back in line for the next pass.
When the outcome is unknown, or the sync stopped during the call, the PDF is never sent
again, and the operator gets one notice naming the file as the drive may hold it. A PDF
that the mail server fails to give is read again by the next pass, behind the others. A file
that is not a PDF, is above 25 MiB or has left the server is not deposited, and the operator
gets one notice. When the `drive` setting is emptied later, the PDFs wait and each pass says that
no drive is set. Any drive that offers a folder takes the PDFs, not only Google Drive. A
failing action does not stop the
other actions of its rule, and the operator is told once per rule.

- `groups` lists the groups with their message and unread counts.
- `group` lists the messages of one group, newest first.
- `week` summarises the groups of the seven days before now, or of the seven days from
  `since` (a date), at most 20 groups and 50 messages per group. A scheduled task can read
  it and write the summary with `day-write`.
- `group-remove` removes a group, for the owner of the box only. Its messages stay in the box,
  and a rule that names the group creates it again at its next match.

The box holds at most 50 groups, 5000 grouped messages and 500 PDF records. A new group past
the bound is refused; a message past it takes the place of the one filed first, and a PDF
the place of the oldest settled record whose notice, if any, the operator has acknowledged.
When every record still waits or has a notice to acknowledge, the PDF is refused and the
operator is told. A message whose PDF is not settled is never evicted. A message of an
excluded domain is in none of these: its memberships, PDF records, notices and links are
erased by the next pass that reads the server, even when the message has already left the
store. A group listing keeps what it showed when the message was filed, so eviction does not
change it.

## Follow-ups

The `followup` setting of a box (a delay such as `3d` or `72h`, empty for none)
tracks the messages the box sends to someone else. A send is a message in the Sent
folder, from one of the box's addresses: a draft is neither tracked nor an answer. The
setting counts from the end of the first sync pass that finds it turned on, or from the
first follow-up change if that comes sooner. A message sent before that moment is
tracked only when its thread has its own rule, even if it was sent after the setting was
written. A message sent only to the box's own addresses is not tracked. Only the latest
send of each thread is tracked. The thread is Gmail's own. On IMAP it is the
first identifier of `References`, else of `In-Reply-To`, else the message's own: an
answer without `References` is linked to its send only when it answers the first
message of the thread.

The `followup` operation sets a rule on the thread of one send. A rule belongs to
its thread: the last rule set on a thread wins (`off` included), it applies to the
latest send of that thread, and it keeps applying when the sends of the thread are
evicted from the local storage. A rule on one thread does not act on another. A
positive delay of at most one year sets the delay, `off` stops the tracking. A zero,
negative or longer delay is refused, and so is a message the box did not send to
someone else.

A reply is a later message of the same thread, from an address that is not one of
the box's addresses, in any folder, and not a draft. The box's addresses include its
aliases: those Gmail lists, or on IMAP only those of the `aliases` setting. Bounces
(`multipart/report`, a missing or unreadable sender, `mailer-daemon` or `postmaster`)
and automatic replies (`Auto-Submitted` other than `no`) do not count. A message that
an exclusion covers when a pass reads it is not stored, so it does not count either. A
reply stored before the exclusion was added did arrive: it still counts until a sync
removes it, and the answer it gave stays. An answered send stays answered for as long as
it is stored: its reply can be evicted without raising a notice again. The answer is
forgotten at the first complete pass after the send itself left the local storage.

When the delay has passed without reply, one operator notice names the recipient,
the subject and the delay. The notice is withdrawn when a reply is read, when the
tracking stops, when the due time changes with the delay, or when the message is no
longer stored after a complete pass. After a change of delay, a new notice comes at the
new due time if there is still no reply. A new send in the same thread moves the
tracking to that send. Nothing is ever sent to the recipient.

Acknowledging a notice clears it only if the operator was given that exact notice:
a withdrawal that was never delivered stays pending, and a notice raised again after
its withdrawal was delivered stays pending until it is delivered and acknowledged.

A notice is raised only once a complete successful pass has started at or after the
due time: a pass that failed, that stopped before its end, or that is older than the
due time raises nothing. The date of the last complete pass is erased before each pass
and written again only when that pass is complete, so nothing is raised during a pass
or after an interrupted one, even when the delay is changed then. A pass does not start
when the date cannot be erased, except with an unreadable follow-up file, which
raises nothing. Messages with an excluded participant are hidden from the listing
and produce no notice. An exclusion added later withdraws the notices of the stored
sends it covers at the next sync or follow-up change.

On an IMAP box a pass examines at most 5000 messages, all folders together, the newest
first in each folder. It is complete when it went through the list of folders to its end
without error and each message it examined was read or excluded. It can then have left a
folder unread, or read in part, because those 5000 messages were used up: a reply left
there is not seen, and a notice can be raised for a send that was answered. An examined
message the server lists without ever returning it keeps the due follow-ups in the stale
state.

A Gmail pass can be complete without a reply too, with the same effect: when the reply
is on the retry list because the server's answer for it is unreadable or too large, and
when a full listing of the box stops at 5000 messages before it reaches the reply.

On IMAP the Sent folder is the one the server marks `\Sent`, whatever its name: without
that mark, nothing is tracked. A send moved out of it is no longer tracked once a pass
has read that folder again. Without the `aliases` setting, a send from an alias is not
tracked, and a later message from an alias in the thread counts as a reply.

After a UIDVALIDITY change, an old entry that was not read again is an unknown state:
it changes nothing. It raises no notice, withdraws none and does not protect from
eviction. What was read before still counts: the old entry of a send takes part in the
choice of the latest send of its thread, and the old entry of a reply still answers.
Only a known fact withdraws a notice:

- a reply that was read;
- a change of the rule, of the delay or of the box's addresses;
- an exclusion;
- a later send in the thread;
- a send read again outside the Sent folder, once its old entry is no longer stored;
- a message that is no longer stored after a complete pass.

This has three consequences for a send known in the Sent folder only by its old entry:

- A notice already raised stays until one of the facts above, even if the send really
  left a renumbered folder that is never read in full, and even if it was read again in
  another folder.
- `followups` does not list the send, even while its notice is still shown.
- After a change of delay, the old notice is withdrawn and the new one is raised only
  once the send is read again in the Sent folder.

The answered state and the notices follow the `Message-Id` of the send, so reading a
folder again neither forgets an answer nor raises a notice twice. There are two
exceptions: a send without `Message-Id`, and a send that was not stored any more at the
end of a complete pass. A pass that is not complete forgets no answer. It also keeps the
notice of a send that is not stored, which may not be read again yet, even if its rule,
its delay or an exclusion changed: the next complete pass settles it.

Eviction does not remove an unanswered tracked send, so that its notice can still be
raised, except a send known in the Sent folder only by its old entry. An unreadable
follow-up file evicts nothing, and neither does an unreadable `imap.json`: the
follow-ups of the box are then refused, and no follow-up notice is raised or withdrawn.

The `followups` operation (read only) lists the open follow-ups only, that is the
tracked sends without reply, nearest due first, with their due date and state:
waiting, unanswered or stale (no complete pass started at or after the due time, which
is also what a due follow-up shows during a pass and after one that did not complete).
The listing is bounded like the other listings: at most 200 entries, with the total
and a line saying the listing was cut.

The tracking state lives in `followups.json` in the box's local storage, and the
notices already raised in `notices.json`, next to the pending ones. The tracking state
is written first: when that write is refused, no notice is raised or withdrawn. When
the write of the notices is refused, a later sync or follow-up change makes up for it,
even for a notice already acknowledged.

## Thread summaries

The plugin calls no model. The agent reads a thread, writes its summary and hands it to
the box, which keeps it in `digests.json`, returns it and says when it is out of date.
Nothing is sent to the mail server.

- `mail thread` returns the visible messages of the thread of a message, oldest first,
  each with its text, and the summary of the thread if there is one. Past 15 messages
  only the newest are returned, and the cut is reported with the total.
- `mail digest` writes the summary of a thread: a text of at most 8 KiB and at most 20
  points of 300 bytes, one per line. The message it names is the last one the agent read:
  the summary covers the visible messages of the thread up to that one, so a message that
  arrived in the meantime makes it stale at once. A new summary replaces the previous one.
- `mail digest-remove` removes the summary of a thread.
- `mail digests` lists the summaries, the most recently written first, with the subject of
  the last message covered and whether the summary is stale. It lists at most 200 of them,
  and the cut is reported.

`digest` and `digest-remove` name a folder, which must hold the message.

A summary is stale when a visible message of its thread is not covered. It is hidden as
soon as one message it covers is no longer visible: excluded, deleted, evicted, or, on an
IMAP box, moved to another folder by another client or without COPYUID (a move made by the
plugin with COPYUID keeps the message visible). An excluded message is answered like an
absent one.

When an exclusion covers a message of a summary, the next pass that reads the server erases
the summary from the disk, at the pace at which the excluded messages leave the store: at
most one every five minutes. A wake-up in between erases and reports nothing, and no
operation shows the summary meanwhile. A summary keeps the domains of the messages it
covers, so it is erased even when the message left the store before the exclusion was set.
If it cannot be erased, that pass reports it, goes on, and the next one tries again. A pass
erases no summary for another reason. Writing a summary drops those whose covered messages
have all left the store. A `digests.json` that cannot be read is reported by each of these
passes and by each operation on summaries, and is kept as it is: it does not stop the pass,
and the excluded messages still leave the store.

## Triage

The plugin calls no model and schedules nothing. A scheduled task of the host runs the agent
with the connections of the person who created it: the agent reads what is left to triage,
decides, and writes its decisions and the summary of the day back to the box. Nothing is sent
to the mail server.

- `mail untriaged` lists the received messages of the inbox that have no decision yet, newest
  first, at most 200 of them, with the total when the list is cut. The messages the box sent
  are not listed.
- `mail triage` records the decision on a message. `as` is `reply` when the message needs an
  answer and `none` when it does not; `reason` is an optional line of at most 300 bytes. A new
  decision replaces the previous one. The folder it names must hold the message, and a message
  the box sent is refused.
- `mail to-reply` lists the messages decided `reply` that the box has not answered yet, the
  oldest first, with their reason and their age in hours. A message the box wrote in the thread
  after it, from one of its addresses or an alias, leaves the list; the decision stays, so the
  message comes back if that reply leaves the box. A reply from someone else does not count.
- `mail day-write` writes the summary of a day: `day` as YYYY-MM-DD, a `text` of at most 8 KiB,
  and the `ids` of the messages it summarises, which the folder it names must hold. A new summary
  replaces the one of the same day. The box keeps 60 days at most: a new day drops the oldest,
  and a day older than all of them is refused.
- `mail days` lists the summaries, the most recent day first, with their text.

A message that still waits for a reply is never evicted. Writing a decision drops those whose
message has left the store. A summary of a day stays when its messages are deleted or evicted.

- An excluded message is in none of these operations. Its decision, and a day summary that
  covers it, are hidden at once, and the next pass that reads the server erases them, even when
  the message has already left the store.
- A failed sync and an eviction delete no decision of a message that is still visible.
- A move made by the plugin with COPYUID keeps the decision of the moved message.
- A `triage.json` or `days.json` that cannot be read is reported by each pass that reads the
  server and by each operation on it, and is kept as it is; it does not stop the pass. Nothing
  is evicted while `triage.json` is unreadable.
- Two writes at the same time keep both decisions.

An instruction for a scheduled task that triages and then writes the summary of the day:

> Each weekday morning, run `mail untriaged` on the box. For each message, record a decision
> with `mail triage`: `reply` when it asks me something or needs a decision from me, `none`
> otherwise, with a short reason. Then write today's summary with `mail day-write`, covering
> the messages you read, in a few lines.

## Links

The box can link a message to a session, an issue, an event, a drive folder or a project. A
link is kept locally in `links.json`. Nothing is sent to the mail server or to the target:
the plugin is not given the sessions, issues, events or projects, so it checks the form of
a target and writes it in its normalized form, and never checks that the target exists.

- `mail link` links a message. It names a folder, which must hold the message, the message
  `id`, the `type` (`session`, `issue`, `event`, `drive` or `project`) and the `target`. Setting
  a link that is already set is not a duplicate and not an error: the answer says `added:
  false`.
- `mail unlink` removes a link, named the same way. A link that is not there is an error.
- `mail links` lists the links, the most recently set first, with the subject of their
  message. The optional `type` filters by type. A `target` filter needs its `type`, since
  the target is read in the form of that type. It lists at most 200 links, and the cut is
  reported with the total.
- `mail read` and `mail thread` show the links of each message.

The target forms, each refused with an error that names the form expected:

- `session`: an identifier without spaces.
- `issue`: `owner/repo#number`, or an https address of an issue or a pull request. An address
  on github.com is written `owner/repo#number`; any other address is kept as it was given.
- `event`: `connection:identifier`, where the connection is a connection name, as for the
  `calendar` setting.
- `drive`: `connection:path`, where the path is relative, holds no `..` segment, and is
  cleaned of its redundant slashes.
- `project`: a name, trimmed of its blanks.

No target holds a control character or an invisible format character, except, in a
project name, the joiner (U+200D) placed between two symbols, as in a composed emoji.

A message holds at most 20 links, a target at most 512 bytes, and the box at most 2000 links.
Past a bound the operation is refused with an error, and no link is dropped.

A link holds its message by the local identity of the message. A move made by the plugin
with COPYUID keeps the link. A move made by another client, or one without COPYUID, appears
as a new identity, as it does for a snooze: the link stays on the old identity and does not
follow the message.

A link to a message is answered like the message itself: `link`, `unlink` and `links` treat an
excluded message as an absent one, and `read` and `thread` do not show it. When an exclusion
covers a message with links, the next pass that reads the server erases those links from the
disk, at the pace of the summaries. A link keeps the domains of its message, so it is erased
even when the message left the store before the exclusion was set. A pass erases no link for
another reason. A linked message is never evicted, and nothing is evicted while
`links.json` cannot be read. A write drops the links whose message has left the store. Two
links set at the same time are both kept.

A `links.json` that cannot be read is reported by each pass and refuses each operation on
links. `read` and `thread` still show the messages and say that their links cannot be read.
The file is kept as it is, does not stop the pass, and the excluded messages still leave
the store.

## Attachment comparison

`mail compare` reads the content of one attachment of a message and compares it with its
previous version in the mailbox. It writes nothing: no store, no server. Gmail is read with
`messages.get` in full format, then `messages.attachments.get`; IMAP is read with `EXAMINE`
and `UID FETCH` of the part with `BODY.PEEK`, so no message is marked as read.

It takes the `mailbox`, the message `id`, and the optional `part`. The `part` names the
attachment by its part identifier or by its file name, in any case. It may be left out when
the message holds one attachment; with several, the call names one, and a name held twice is
refused.

The previous version is the attachment of the same file name in the newest visible message
received before this one, a copy of this message in another folder left aside. The name matches without regard to case, and a trailing version
marker counts as the same name: `v2`, `_v3`, `(1)` and `-final` are removed from the stem before
the comparison, so `budget_v2.xlsx` and `Budget.xlsx` share one name. The search looks first in
the thread of the message, then among the messages of its sender. An excluded message is never
the previous version, and it is never named: its `id` gives the answer of a message that is not
there. A message without an earlier version is an answer, not an error.

The answer names the two messages compared, with their identifier, date, file name and size,
and says whether the bytes are identical. For a readable type the answer gives a line diff:

- text (`text/*`, `application/json`, `application/xml`, or a file named `.txt`, `.csv`, `.md`,
  `.json` or `.xml` whatever type its part declares), decoded with the charset of its part;
- Word documents (`.docx`), whose paragraphs are read from the main part of the archive, with
  tabs and line breaks kept.

Any other type, a PDF for example, is compared by its bytes and its sizes only, and the answer
says it is not read. The diff lists the removed lines with `-` and the added ones with `+`. It
is cut at 64 KiB and the cut is announced. When either side has more than 2000 lines, the
content is not compared line by line, and the answer says so. When only the formatting of a
Word document changed, the answer says that the text is the same.

The bounds:

- an attachment above 25 MiB is refused before any download, when its declared size says so,
  and a content above 25 MiB is refused as it is read;
- an IMAP part is read up to twice that size on the wire, so a part whose encoding is larger
  than that is refused;
- a `.docx` whose main part decompresses above 8 MiB or nests its elements more than 256 levels
  deep, or whose archive holds more than 1000 entries, is not read;
- neither the content of an attachment, nor its file name, nor a token appears in an error or
  a log.

An error says why nothing was compared: the message or the attachment is gone from the server,
the UIDVALIDITY of an IMAP folder changed since the last sync, an attachment is too large, or
its encoding cannot be decoded.

## Text on a terminal

The text of an operation holds what other people wrote. Every control character except the tab
and the line break, and every character that forces the order of the text, is replaced
with `�`, so a message or a file cannot drive the terminal that shows it. The data of the
answer keeps what was received.

## Errors

Every error an operator can see has a catalogue key in `locales/en.json` and
`locales/fr.json`. Sign-in expiry is reported as `ErrSignInExpired`, matched with
`errors.Is`. A Gmail answer with a failing status is reported with its status
code, and an answer above the read limit as `ErrResponseTooLarge`. A transport
failure is reported as `ErrUnreachable` without the request URL, so it carries
neither a search term, an address nor a page token. Errors never contain a
token, a password or mail content.

## Peer hook and mailapi

The connector offers its metadata search to its peers through the `Peer` hook
of `connector.Hooks`. The types a peer needs (`MailSearchQuery`,
`MailMetadata` and `MetadataSearcher`) live in `mailapi`, a Go module of its own,
versioned by its `mailapi/vX.Y.Z` tags and without any dependency: a peer imports
it without pulling the connector. The search answers with metadata only, never a
body or an attachment, and honours the `exclude` setting. A mail matches when at
least one of the participants of the query is its sender or one of its recipients,
and a query without any participant is refused.

Google Workspace accounts use the `gmail` kind and the Gmail API unchanged.

## Desktop interface

The desktop app adds a Mail entry to its rail. Its Mailboxes view lists the connected mailboxes and the newest synced messages of each one (sender, subject and date), read only. The declaration is the `ui/` folder, `ui/ui.json` and its icons, embedded in the plugin and checked by the tests.
