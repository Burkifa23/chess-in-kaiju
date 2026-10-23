//go:build !kaiju

package main

// Outside the Kaiju build (plain `go test ./...` in this module) only the
// pure logic compiles; Kaiju supplies the real main when built with -tags kaiju.
func main() {}
