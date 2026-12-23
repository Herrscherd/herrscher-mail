# herrscher-mail

**The mail connector of herrscher.** It gives the `mail` family its kinds
(Gmail first) and its operations, and owns everything the providers need.
herrscher does the rest: the verbs, the self tools, the access of each agent,
the approval of each write, the journal and the local files.

## Synchronisation

Each pass of the Gmail connector first lists the mailbox with
`includeSpamTrash=true`, then follows `users.history.list` from the history
identifier saved at the start of that listing. The cursor only advances once the
changes it covers are written locally, so a capped or interrupted pass resumes
where it stopped, with no gap and no repeat. A history cursor that Gmail no
longer accepts (HTTP 404) makes the connector list the mailbox again.

- A label change or a deletion comes from history. A message is removed locally
  only on a `messagesDeleted` event from Gmail. A message missing from a listing
  is never treated as deleted.
- A pass that fails at any step deletes nothing locally.
- Each pass examines at most a fixed number of unknown messages. Known messages
  cost nothing; excluded messages are examined again on each pass until the
  listing completes.

## Local storage

Messages are kept as one JSON file per message, with an index that is a cache:
when it is missing, stale or unreadable, it is rebuilt from the files. The
library holds at most 5000 messages. The oldest are evicted first, and starred
messages are never evicted.

A stored message holds its headers (sender, recipients including Bcc, subject,
Message-ID, In-Reply-To, References, date), its labels, a snippet and a text
body. The body is the `text/plain` part, or the text of the `text/html` part
with `script`, `style`, `head` and `template` skipped. Attachments are kept as
metadata only (part identifier, name, type and size): their content is never
stored or downloaded.

A message whose Bcc, sender or recipient is under an excluded domain is never
stored, and no read operation renders it.

## Errors

Every error an operator can see has a catalogue key in `locales/en.json` and
`locales/fr.json`. Sign-in expiry is reported as `ErrSignInExpired`, matched with
`errors.Is`. A Gmail answer with a failing status is reported with its status
code, and an answer above the read limit as `ErrResponseTooLarge`. Errors never
contain a token, a password or mail content.

## Peer hook and mailapi

The connector offers its metadata search to its peers through the `Peer` hook
of `contracts.ConnectorHooks`. The types a peer needs (`MailSearchQuery`,
`MailMetadata`, `MetadataSearcher` and the merge of several results) live in the
`mailapi` package, which has no dependency on Gmail. The search answers with
metadata only, never a body or an attachment, and honours the `exclude` setting.

Google Workspace accounts use the `gmail` kind and the Gmail API unchanged.

## Desktop interface

The desktop app adds a Mail entry to its rail. Its Mailboxes view lists the connected mailboxes and the newest synced messages of each one (sender, subject and date), read only. The declaration is the `ui/` folder, `ui/ui.json` and its icons, embedded in the plugin and checked by the tests.
