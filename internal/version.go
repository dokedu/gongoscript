// Package internal identifies builds that share a snapshot format.
package internal

import (
	"crypto/sha256"
	"embed"
	"io/fs"
)

//go:embed engine syntax jsstring
var sources embed.FS

// BuildID covers the parser, instruction layout, VM and standard library.
var BuildID = func() []byte {
	h := sha256.New()
	err := fs.WalkDir(sources, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := sources.ReadFile(path)
		if err != nil {
			return err
		}
		h.Write([]byte(path))
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
		return nil
	})
	if err != nil {
		panic(err)
	}
	return h.Sum(nil)
}()
