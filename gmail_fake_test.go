package mail

type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type messagePart struct {
	PartID   string        `json:"partId"`
	MimeType string        `json:"mimeType"`
	Filename string        `json:"filename"`
	Headers  []header      `json:"headers"`
	Body     partBody      `json:"body"`
	Parts    []messagePart `json:"parts"`
}

type partBody struct {
	Data string `json:"data"`
	Size int64  `json:"size"`
}

type rawMessage struct {
	ID           string      `json:"id"`
	ThreadID     string      `json:"threadId"`
	LabelIDs     []string    `json:"labelIds"`
	Snippet      string      `json:"snippet"`
	InternalDate string      `json:"internalDate"`
	Payload      messagePart `json:"payload"`
}

type messageRef struct {
	ID       string   `json:"id"`
	LabelIDs []string `json:"labelIds"`
}

type idPage struct {
	Messages      []messageRef `json:"messages"`
	NextPageToken string       `json:"nextPageToken"`
}

type historyRecord struct {
	MessagesAdded   []historyItem `json:"messagesAdded"`
	MessagesDeleted []historyItem `json:"messagesDeleted"`
	LabelsAdded     []historyItem `json:"labelsAdded"`
	LabelsRemoved   []historyItem `json:"labelsRemoved"`
}

type historyItem struct {
	Message messageRef `json:"message"`
}

type historyPage struct {
	History       []historyRecord `json:"history"`
	NextPageToken string          `json:"nextPageToken"`
	HistoryID     string          `json:"historyId"`
}

type modifyRequest struct {
	IDs            []string `json:"ids"`
	AddLabelIDs    []string `json:"addLabelIds,omitempty"`
	RemoveLabelIDs []string `json:"removeLabelIds,omitempty"`
}

const maxAttempts = 4

const pathBatchModify = "/messages/batchModify"
