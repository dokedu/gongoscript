package engine

import (
	"embed"
	"strings"
)

// These helpers run in ordinary VM frames so their callbacks can suspend.
//
//go:embed prelude/*.js
var preludeFiles embed.FS

func preludeSource() string {
	files, err := preludeFiles.ReadDir("prelude")
	if err != nil {
		panic(err)
	}
	parts := make([]string, 0, len(files))
	for _, file := range files {
		data, err := preludeFiles.ReadFile("prelude/" + file.Name())
		if err != nil {
			panic(err)
		}
		parts = append(parts, string(data))
	}
	return strings.Join(parts, "\n")
}
