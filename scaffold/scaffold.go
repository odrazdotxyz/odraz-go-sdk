// Package scaffold holds the conventions by which Odraz applications organise a drive, so that every application
// that opens it (the web page, the phone app, a desktop app, your own) agrees. Everything of ours lives in one
// reserved folder, Dir, and nothing of ours lives outside it:
//
//	/.odraz/manifest.json          how the drive is organised (package manifest)
//	/.odraz/favorites/<hash>.json  one marker per favorite picture (package favorites)
//	/.odraz/archive/photos/...     the archive's records and thumbnails (the archive-companion library)
//
// It needs only a files.FS, so it works on WebDAV, S3 or a local folder alike, and it adds nothing to an application
// that imports only the files package. Each feature has its own subfolder with one small file per item, so that two
// devices never overwrite each other. Whatever is read from a drive is untrusted input.
package scaffold

import (
	"strings"

	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

// Dir is the reserved folder for everything an Odraz application writes in a drive.
const Dir = "/.odraz"

// Inside reports whether p is the reserved folder or something in it. A path that cannot be cleaned (it leaves the
// drive, or is empty) counts as inside: it is not the application's to touch. Letters are compared without case,
// as some servers fold case.
func Inside(p string) bool {
	c, err := files.CleanPath(p)
	if err != nil || strings.TrimSpace(p) == "" {
		return true
	}
	c = strings.ToLower(c)
	return c == Dir || strings.HasPrefix(c, Dir+"/")
}
