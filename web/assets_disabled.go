//go:build !embedweb

package web

import "io/fs"

// Assets returns nil unless the binary is built with the embedweb tag.
func Assets() fs.FS {
	return nil
}
