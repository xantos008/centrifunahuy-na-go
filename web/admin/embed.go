// Copyright 2026 the Cedrazeka authors. Licensed under Apache-2.0.

// Package adminui provides the embedded Cedrazeka console.
package adminui

import (
	"embed"
	"io/fs"
)

//go:embed dist
var assets embed.FS

// FileSystem returns the console build with index.html at its root.
func FileSystem() fs.FS {
	dist, err := fs.Sub(assets, "dist")
	if err != nil {
		panic(err)
	}
	return dist
}
