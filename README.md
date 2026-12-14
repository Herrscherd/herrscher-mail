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

The connector exposes the search through its `MailSearch` hook, so the host reaches it
through `contracts.Connector.SearchMailMetadata`. The host decides which mail instances
a search may query: the connector answers only the instance it is called for.

Google Workspace accounts use the `gmail` kind and the Gmail API unchanged: the
same OAuth endpoint, the same scope and the same search serve them. The tests
of `search_test.go` run the search against a fake Gmail server, not against a
Workspace account: they prove the requests (metadata format only, no bodies),
not Workspace behaviour.

## Desktop interface

The desktop app adds a Mail entry to its rail. Its Mailboxes view lists the connected mailboxes and the newest synced messages of each one (sender, subject and date), read only. The declaration is the `ui/` folder, `ui/ui.json` and its icons, embedded in the plugin and checked by the tests.
