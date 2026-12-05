package mail

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
)

//go:embed locales
var localeFS embed.FS

type localeRoot struct{}

func (localeRoot) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := localeFS.Open(path.Join("locales", name))
	if err != nil {
		return nil, fmt.Errorf("mail locales: %w", err)
	}
	return file, nil
}
