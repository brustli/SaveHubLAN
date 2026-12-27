package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var embeddedFiles embed.FS

// StaticFS returns the embedded Web UI filesystem rooted at static/.
func StaticFS() (fs.FS, error) {
	return fs.Sub(embeddedFiles, "static")
}
