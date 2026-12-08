# herrscher-mail

**The mail connector of herrscher.** It gives the `mail` family its kinds
(Gmail first) and its operations, and owns everything the providers need.
herrscher does the rest: the verbs, the self tools, the access of each agent,
the approval of each write, the journal and the local files.

## Metadata search

The connector implements `contracts.MailMetadataSearcher` for Gmail: it answers
a `MailSearchQuery` (participants, normalized subject, window, optional thread,
limit) with `contracts.MailMetadata` only: identifier, thread, subject, sender,
recipients and date.

- It reads the headers of each message (`format=metadata`) and never downloads
  a body or an attachment (`format=full` is never requested by the search).
- Each participant must be a bare email address; anything else is refused before
  any call to Gmail, and so is a query without participant.
- The search honours the `exclude` setting of the connector: a message with a
  correspondent under an excluded domain never reaches the result.
- The limit is enforced on the result, whatever Gmail returns.
- The search needs the `gmail.readonly` scope the connector already declares.

The host decides which mail instances a search may query: the connector answers
only the instance it is called for.

Google Workspace accounts use the `gmail` kind and the Gmail API unchanged: the
same OAuth endpoint, the same scope and the same search serve them.

The IMAP search (`imap.go`) asks the server for the messages of INBOX that match
the query (`SEARCH` with the window, the normalized subject and the participants
in `FROM`, `TO` and `CC`), then reads their headers with
`BODY.PEEK[HEADER.FIELDS (SUBJECT FROM TO CC DATE MESSAGE-ID REFERENCES IN-REPLY-TO)]`.
It opens INBOX read only, never marks a message read, never asks for a body and
authenticates with XOAUTH2 over TLS. Its account kind is not registered yet: the
sign in of an IMAP provider has to be chosen first.
