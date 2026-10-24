package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"testing"
)

// Review finding from the first real run: Kaiju's glTF loader requires vertex
// normals and the Polycam scan has none, so the client reads it itself.
func TestLoadScanRealFile(t *testing.T) {
	data, err := os.ReadFile("../../source/Polycam auto shoot .glb")
	if err != nil {
		t.Skip("scan not present:", err)
	}
	s, err := LoadScan(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Pos) != 56856 || len(s.UV) != 56856 || len(s.Normal) != 56856 || len(s.Index) != 300000 {
		t.Fatalf("pos=%d uv=%d nrm=%d idx=%d", len(s.Pos), len(s.UV), len(s.Normal), len(s.Index))
	}
	for i, n := range s.Normal {
		if l := math.Sqrt(float64(n[0]*n[0] + n[1]*n[1] + n[2]*n[2])); math.Abs(l-1) > 1e-3 && l != 0 {
			t.Fatalf("normal %d has length %v", i, l)
		}
	}
	if !bytes.HasPrefix(s.BaseColor, []byte{0xFF, 0xD8}) || len(s.BaseColor) != 1952296 {
		t.Fatalf("base colour is not the albedo jpeg (%d bytes)", len(s.BaseColor))
	}
}

// glb builds a minimal GLB with one triangle in the XY plane.
func glb(t *testing.T) []byte { return glbWith(nil) }

// glbWith is glb with a hook to change the glTF document before encoding.
func glbWith(edit func(doc map[string]any)) []byte {
	var bin bytes.Buffer
	binary.Write(&bin, binary.LittleEndian, []float32{0, 0, 0, 1, 0, 0, 0, 1, 0}) // positions
	binary.Write(&bin, binary.LittleEndian, []float32{0, 0, 1, 0, 0, 1})          // uvs
	binary.Write(&bin, binary.LittleEndian, []uint16{0, 1, 2, 0})                 // indices + pad
	doc := map[string]any{
		"asset":  map[string]any{"version": "2.0"},
		"meshes": []any{map[string]any{"primitives": []any{map[string]any{"attributes": map[string]any{"POSITION": 0, "TEXCOORD_0": 1}, "indices": 2}}}},
		"accessors": []any{
			map[string]any{"bufferView": 0, "componentType": 5126, "count": 3, "type": "VEC3"},
			map[string]any{"bufferView": 1, "componentType": 5126, "count": 3, "type": "VEC2"},
			map[string]any{"bufferView": 2, "componentType": 5123, "count": 3, "type": "SCALAR"},
		},
		"bufferViews": []any{
			map[string]any{"buffer": 0, "byteOffset": 0, "byteLength": 36},
			map[string]any{"buffer": 0, "byteOffset": 36, "byteLength": 24},
			map[string]any{"buffer": 0, "byteOffset": 60, "byteLength": 6},
		},
	}
	if edit != nil {
		edit(doc)
	}
	js, _ := json.Marshal(doc)
	for len(js)%4 != 0 {
		js = append(js, ' ')
	}
	var out bytes.Buffer
	out.WriteString("glTF")
	binary.Write(&out, binary.LittleEndian, []uint32{2, uint32(12 + 8 + len(js) + 8 + bin.Len())})
	binary.Write(&out, binary.LittleEndian, []uint32{uint32(len(js)), 0x4E4F534A})
	out.Write(js)
	binary.Write(&out, binary.LittleEndian, []uint32{uint32(bin.Len()), 0x004E4942})
	out.Write(bin.Bytes())
	return out.Bytes()
}

func TestLoadScanComputesNormals(t *testing.T) {
	s, err := LoadScan(glb(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range s.Normal {
		if n != [3]float32{0, 0, 1} {
			t.Fatalf("normal %v, want +Z for a counter-clockwise XY triangle", n)
		}
	}
	if s.Index[2] != 2 || s.UV[1] != [2]float32{1, 0} || s.BaseColor != nil {
		t.Fatalf("%+v", s)
	}
}

func TestLoadScanRejectsGarbage(t *testing.T) {
	good := glb(t)
	for name, b := range map[string][]byte{
		"empty":     nil,
		"magic":     append([]byte("glTX"), good[4:]...),
		"truncated": good[:len(good)-10],
	} {
		if _, err := LoadScan(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// Review finding: a negative material/texture/image index panicked.
func TestLoadScanNegativeIndicesDoNotPanic(t *testing.T) {
	g := glbWith(func(doc map[string]any) {
		prim := doc["meshes"].([]any)[0].(map[string]any)["primitives"].([]any)[0].(map[string]any)
		prim["material"] = -1
		doc["materials"] = []any{map[string]any{}}
	})
	if _, err := LoadScan(g); err != nil {
		t.Fatal(err) // no material is fine; it must just not panic
	}
}
