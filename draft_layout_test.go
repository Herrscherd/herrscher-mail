package mail

import (
	"path/filepath"
	"time"
)

const (
	draftCopyPrefix = ".copy-"
	staleCopyAge    = time.Hour
)

func draftFile(identifier string) string {
	return filepath.Join("drafts", identifier+".json")
}

func draftFilesDir(identifier string) string {
	return filepath.Join("drafts", identifier+".files")
}
