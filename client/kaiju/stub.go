//go:build !kaiju

package main

// Outside the Kaiju build only the pure logic compiles; Kaiju supplies the
// real main when built with -tags kaiju. This main is the build-time sound
// generator: `go run ./client/kaiju <dir>` writes the WAVs into dir.

import (
	"log"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: go run ./client/kaiju <output dir>")
	}
	for name, b := range SoundFiles() {
		if err := os.WriteFile(filepath.Join(os.Args[1], name), b, 0o644); err != nil {
			log.Fatal(err)
		}
	}
}
