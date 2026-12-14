package mail

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
)

//go:embed ui
var uiFiles embed.FS

type uiRoot struct{}

func (uiRoot) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	file, err := uiFiles.Open(path.Join("ui", name))
	if err != nil {
		return nil, fmt.Errorf("mail interface: %w", err)
	}
	return file, nil
}
