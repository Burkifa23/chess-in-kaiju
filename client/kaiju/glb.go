package main

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// Scan is the first mesh primitive of a GLB file, ready for upload.
type Scan struct {
	Pos       [][3]float32
	UV        [][2]float32
	Normal    [][3]float32 // smooth per-vertex normals, computed (Polycam exports none)
	Index     []uint32
	BaseColor []byte // embedded base-colour image (JPEG/PNG), nil if none
}

type gltfDoc struct {
	Meshes []struct {
		Primitives []struct {
			Attributes map[string]int `json:"attributes"`
			Indices    *int           `json:"indices"`
			Material   *int           `json:"material"`
		} `json:"primitives"`
	} `json:"meshes"`
	Accessors []struct {
		BufferView    int    `json:"bufferView"`
		ByteOffset    int    `json:"byteOffset"`
		ComponentType int    `json:"componentType"`
		Count         int    `json:"count"`
		Type          string `json:"type"`
	} `json:"accessors"`
	BufferViews []struct {
		ByteOffset int `json:"byteOffset"`
		ByteLength int `json:"byteLength"`
		ByteStride int `json:"byteStride"`
	} `json:"bufferViews"`
	Materials []struct {
		PBR struct {
			BaseColorTexture *struct {
				Index int `json:"index"`
			} `json:"baseColorTexture"`
		} `json:"pbrMetallicRoughness"`
	} `json:"materials"`
	Textures []struct {
		Source int `json:"source"`
	} `json:"textures"`
	Images []struct {
		BufferView *int `json:"bufferView"`
	} `json:"images"`
}

// LoadScan reads a binary glTF (GLB): positions, UVs and indices of the
// first primitive, plus its base-colour image. It computes normals because
// Kaiju's own loader rejects meshes without them.
// ponytail: first primitive only, no node transforms; enough for one scanned object.
func LoadScan(data []byte) (*Scan, error) {
	le := binary.LittleEndian
	if len(data) < 20 || string(data[:4]) != "glTF" || le.Uint32(data[4:]) != 2 {
		return nil, errors.New("glb: not a glTF 2.0 binary")
	}
	if int(le.Uint32(data[8:])) > len(data) {
		return nil, errors.New("glb: truncated")
	}
	jsonLen := int(le.Uint32(data[12:]))
	if le.Uint32(data[16:]) != 0x4E4F534A || 20+jsonLen+8 > len(data) {
		return nil, errors.New("glb: bad JSON chunk")
	}
	var doc gltfDoc
	if err := json.Unmarshal(data[20:20+jsonLen], &doc); err != nil {
		return nil, fmt.Errorf("glb: %w", err)
	}
	binStart := 20 + jsonLen + 8
	binLen := int(le.Uint32(data[20+jsonLen:]))
	if le.Uint32(data[24+jsonLen:]) != 0x004E4942 || binStart+binLen > len(data) {
		return nil, errors.New("glb: bad BIN chunk")
	}
	bin := data[binStart : binStart+binLen]
	if len(doc.Meshes) == 0 || len(doc.Meshes[0].Primitives) == 0 {
		return nil, errors.New("glb: no mesh")
	}
	prim := doc.Meshes[0].Primitives[0]

	// view returns the bytes of a buffer view, bounds-checked.
	view := func(i int) ([]byte, int, error) {
		if i < 0 || i >= len(doc.BufferViews) {
			return nil, 0, fmt.Errorf("glb: buffer view %d missing", i)
		}
		v := doc.BufferViews[i]
		if v.ByteOffset < 0 || v.ByteLength < 0 || v.ByteOffset+v.ByteLength > len(bin) {
			return nil, 0, fmt.Errorf("glb: buffer view %d out of range", i)
		}
		return bin[v.ByteOffset : v.ByteOffset+v.ByteLength], v.ByteStride, nil
	}
	// floats reads accessor i as count vectors of n float32s.
	floats := func(i, n int) ([]float32, int, error) {
		if i < 0 || i >= len(doc.Accessors) {
			return nil, 0, fmt.Errorf("glb: accessor %d missing", i)
		}
		a := doc.Accessors[i]
		if a.ComponentType != 5126 {
			return nil, 0, fmt.Errorf("glb: accessor %d is not float", i)
		}
		b, stride, err := view(a.BufferView)
		if err != nil {
			return nil, 0, err
		}
		if stride == 0 {
			stride = 4 * n
		}
		if a.Count < 0 || a.ByteOffset < 0 || (a.Count > 0 && a.ByteOffset+(a.Count-1)*stride+4*n > len(b)) {
			return nil, 0, fmt.Errorf("glb: accessor %d out of range", i)
		}
		out := make([]float32, 0, a.Count*n)
		for e := range a.Count {
			for c := range n {
				out = append(out, math.Float32frombits(le.Uint32(b[a.ByteOffset+e*stride+4*c:])))
			}
		}
		return out, a.Count, nil
	}

	pi, ok := prim.Attributes["POSITION"]
	if !ok {
		return nil, errors.New("glb: no POSITION")
	}
	pos, nv, err := floats(pi, 3)
	if err != nil {
		return nil, err
	}
	s := &Scan{Pos: make([][3]float32, nv), UV: make([][2]float32, nv), Normal: make([][3]float32, nv)}
	for i := range nv {
		s.Pos[i] = [3]float32{pos[3*i], pos[3*i+1], pos[3*i+2]}
	}
	if ti, ok := prim.Attributes["TEXCOORD_0"]; ok {
		uv, n, err := floats(ti, 2)
		if err != nil {
			return nil, err
		}
		if n != nv {
			return nil, errors.New("glb: UV count differs from position count")
		}
		for i := range nv {
			s.UV[i] = [2]float32{uv[2*i], uv[2*i+1]}
		}
	}

	if prim.Indices == nil {
		for i := range nv {
			s.Index = append(s.Index, uint32(i))
		}
	} else {
		i := *prim.Indices
		if i < 0 || i >= len(doc.Accessors) {
			return nil, errors.New("glb: index accessor missing")
		}
		a := doc.Accessors[i]
		b, _, err := view(a.BufferView)
		if err != nil {
			return nil, err
		}
		size := map[int]int{5121: 1, 5123: 2, 5125: 4}[a.ComponentType]
		if size == 0 || a.Count < 0 || a.ByteOffset < 0 || a.ByteOffset+a.Count*size > len(b) {
			return nil, errors.New("glb: bad index accessor")
		}
		s.Index = make([]uint32, a.Count)
		for k := range a.Count {
			o := a.ByteOffset + k*size
			switch size {
			case 1:
				s.Index[k] = uint32(b[o])
			case 2:
				s.Index[k] = uint32(le.Uint16(b[o:]))
			default:
				s.Index[k] = le.Uint32(b[o:])
			}
			if int(s.Index[k]) >= nv {
				return nil, errors.New("glb: index out of range")
			}
		}
	}
	if len(s.Index)%3 != 0 {
		return nil, errors.New("glb: index count is not a multiple of 3")
	}

	// Smooth normals: sum the (area-weighted) face normals at each vertex.
	for t := 0; t < len(s.Index); t += 3 {
		a, b, c := s.Pos[s.Index[t]], s.Pos[s.Index[t+1]], s.Pos[s.Index[t+2]]
		u := [3]float32{b[0] - a[0], b[1] - a[1], b[2] - a[2]}
		v := [3]float32{c[0] - a[0], c[1] - a[1], c[2] - a[2]}
		n := [3]float32{u[1]*v[2] - u[2]*v[1], u[2]*v[0] - u[0]*v[2], u[0]*v[1] - u[1]*v[0]}
		for _, k := range s.Index[t : t+3] {
			for d := range 3 {
				s.Normal[k][d] += n[d]
			}
		}
	}
	for i, n := range s.Normal {
		if l := float32(math.Sqrt(float64(n[0]*n[0] + n[1]*n[1] + n[2]*n[2]))); l > 0 {
			s.Normal[i] = [3]float32{n[0] / l, n[1] / l, n[2] / l}
		}
	}

	inRange := func(i, n int) bool { return i >= 0 && i < n }
	if prim.Material != nil && inRange(*prim.Material, len(doc.Materials)) {
		if bt := doc.Materials[*prim.Material].PBR.BaseColorTexture; bt != nil && inRange(bt.Index, len(doc.Textures)) {
			if src := doc.Textures[bt.Index].Source; inRange(src, len(doc.Images)) && doc.Images[src].BufferView != nil {
				if b, _, err := view(*doc.Images[src].BufferView); err == nil {
					s.BaseColor = b
				}
			}
		}
	}
	return s, nil
}
