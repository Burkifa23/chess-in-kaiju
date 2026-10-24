package main

import (
	"encoding/binary"
	"testing"
)

func TestSoundsAreValidWAVs(t *testing.T) {
	files := SoundFiles()
	if len(files) != len(soundFile)-1 { // every Sound but SoundNone
		t.Fatalf("%d files", len(files))
	}
	for name, b := range files {
		le := binary.LittleEndian
		if string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || string(b[36:40]) != "data" {
			t.Fatalf("%s: bad header", name)
		}
		if int(le.Uint32(b[4:])) != len(b)-8 || int(le.Uint32(b[40:])) != len(b)-44 {
			t.Fatalf("%s: chunk sizes wrong", name)
		}
		if le.Uint16(b[20:]) != 1 || le.Uint16(b[22:]) != 1 || le.Uint32(b[24:]) != sampleRate || le.Uint16(b[34:]) != 16 {
			t.Fatalf("%s: want 16-bit mono PCM at %d Hz", name, sampleRate)
		}
		n := (len(b) - 44) / 2
		if d := float64(n) / sampleRate; d < 0.05 || d > 1 {
			t.Fatalf("%s: %.2f s long", name, d)
		}
		var peak int
		for i := range n {
			peak = max(peak, abs(int(int16(le.Uint16(b[44+2*i:])))))
		}
		if peak < 8000 || peak >= 32000 {
			t.Fatalf("%s: peak %d, want audible without clipping", name, peak)
		}
		if last := abs(int(int16(le.Uint16(b[len(b)-2:])))); last > 100 {
			t.Fatalf("%s: ends at %d, would click", name, last)
		}
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
