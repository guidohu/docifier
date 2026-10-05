// Package webui embeds the built Vue single-page app (see /web) directly
// into the docifier binary, so the whole app stays a single executable.
//
// dist/ is produced by `cd web && npm run build` (vite.config.js writes it
// straight here, since go:embed can't reach outside its own package
// directory). It's committed so `go build` works without Node installed;
// run the frontend build again and commit the result whenever /web changes.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFS embed.FS

// FS returns the built SPA's files rooted at dist/.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err) // only possible if dist/ wasn't built before compiling
	}
	return sub
}
