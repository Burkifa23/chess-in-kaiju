package main

// Sound effects, synthesized as 16-bit mono WAVs by `go run ./client/kaiju <dir>`
// (stub.go) at build time, so no binary audio lives in the repo.

import (
	"encoding/binary"
	"math"
)

const sampleRate = 22050

// soundFile is each Sound's file in game_content.
var soundFile = [...]string{
	SoundNone:    "",
	SoundMove:    "move.wav",
	SoundCapture: "capture.wav",
	SoundCheck:   "check.wav",
	SoundOver:    "gameover.wav",
	SoundLowTime: "lowtime.wav",
}

// tone is one partial: a sine at hz starting at start seconds, decaying by
// e every decay seconds, lasting dur.
type tone struct{ hz, start, dur, decay, amp float64 }

var soundTones = map[Sound][]tone{
	SoundMove:    {{520, 0, 0.09, 0.02, 0.7}, {1240, 0, 0.05, 0.008, 0.3}},                            // wooden tock
	SoundCapture: {{330, 0, 0.16, 0.04, 0.7}, {740, 0, 0.06, 0.01, 0.4}, {500, 0.05, 0.1, 0.03, 0.5}}, // heavier double knock
	SoundCheck:   {{880, 0, 0.12, 0.08, 0.5}, {1320, 0.11, 0.16, 0.08, 0.5}},
	SoundOver:    {{660, 0, 0.3, 0.2, 0.5}, {523, 0.2, 0.3, 0.2, 0.5}, {392, 0.4, 0.4, 0.25, 0.5}},
	SoundLowTime: {{1000, 0, 0.08, 0.2, 0.45}, {1000, 0.12, 0.08, 0.2, 0.45}},
}

// SoundFiles renders every sound to WAV bytes, keyed by file name.
func SoundFiles() map[string][]byte {
	out := map[string][]byte{}
	for s, tones := range soundTones {
		out[soundFile[s]] = wav(synth(tones))
	}
	return out
}

func synth(tones []tone) []float64 {
	var end float64
	for _, t := range tones {
		end = max(end, t.start+t.dur)
	}
	buf := make([]float64, int(end*sampleRate))
	for _, t := range tones {
		n, s0 := int(t.dur*sampleRate), int(t.start*sampleRate)
		for i := 0; i < n && s0+i < len(buf); i++ {
			x := float64(i) / sampleRate
			env := math.Exp(-x/t.decay) * min(x/0.003, 1, (t.dur-x)/0.005) // 3 ms attack, 5 ms release: no clicks
			buf[s0+i] += t.amp * env * math.Sin(2*math.Pi*t.hz*x)
		}
	}
	return buf
}

func wav(samples []float64) []byte {
	le := binary.LittleEndian
	b := make([]byte, 44, 44+2*len(samples))
	copy(b, "RIFF\x00\x00\x00\x00WAVEfmt ")
	le.PutUint32(b[16:], 16)           // fmt chunk size
	le.PutUint16(b[20:], 1)            // PCM
	le.PutUint16(b[22:], 1)            // mono
	le.PutUint32(b[24:], sampleRate)   // sample rate
	le.PutUint32(b[28:], sampleRate*2) // byte rate
	le.PutUint16(b[32:], 2)            // block align
	le.PutUint16(b[34:], 16)           // bits per sample
	copy(b[36:], "data")
	for _, s := range samples {
		b = le.AppendUint16(b, uint16(int16(max(-1, min(s, 1))*32000)))
	}
	le.PutUint32(b[4:], uint32(len(b)-8))
	le.PutUint32(b[40:], uint32(len(b)-44))
	return b
}
