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
	Normal    [][3]float32 // from the file, or computed smooth normals (Polycam exports none)
	Index     []uint32
	BaseColor []byte // embedded base-colour image (JPEG/PNG), nil if none
}

type gltfPrim struct {
	Attributes map[string]int `json:"attributes"`
	Indices    *int           `json:"indices"`
	Material   *int           `json:"material"`
}

type gltfDoc struct {
	Scene  int `json:"scene"`
	Scenes []struct {
		Nodes []int `json:"nodes"`
	} `json:"scenes"`
	Nodes []struct {
		Name        string    `json:"name"`
		Mesh        *int      `json:"mesh"`
		Children    []int     `json:"children"`
		Matrix      []float64 `json:"matrix"`
		Translation []float64 `json:"translation"`
		Rotation    []float64 `json:"rotation"`
		Scale       []float64 `json:"scale"`
	} `json:"nodes"`
	Meshes []struct {
		Primitives []gltfPrim `json:"primitives"`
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

// glbFile is a parsed GLB: its JSON document and binary chunk.
type glbFile struct {
	doc gltfDoc
	bin []byte
}

var le = binary.LittleEndian

func parseGLB(data []byte) (*glbFile, error) {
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
	f := &glbFile{}
	if err := json.Unmarshal(data[20:20+jsonLen], &f.doc); err != nil {
		return nil, fmt.Errorf("glb: %w", err)
	}
	binStart := 20 + jsonLen + 8
	binLen := int(le.Uint32(data[20+jsonLen:]))
	if le.Uint32(data[24+jsonLen:]) != 0x004E4942 || binStart+binLen > len(data) {
		return nil, errors.New("glb: bad BIN chunk")
	}
	f.bin = data[binStart : binStart+binLen]
	return f, nil
}

// view returns the bytes of a buffer view, bounds-checked.
func (f *glbFile) view(i int) ([]byte, int, error) {
	if i < 0 || i >= len(f.doc.BufferViews) {
		return nil, 0, fmt.Errorf("glb: buffer view %d missing", i)
	}
	v := f.doc.BufferViews[i]
	if v.ByteOffset < 0 || v.ByteLength < 0 || v.ByteOffset+v.ByteLength > len(f.bin) {
		return nil, 0, fmt.Errorf("glb: buffer view %d out of range", i)
	}
	return f.bin[v.ByteOffset : v.ByteOffset+v.ByteLength], v.ByteStride, nil
}

// floats reads accessor i as count vectors of n float32s.
func (f *glbFile) floats(i, n int) ([]float32, int, error) {
	if i < 0 || i >= len(f.doc.Accessors) {
		return nil, 0, fmt.Errorf("glb: accessor %d missing", i)
	}
	a := f.doc.Accessors[i]
	if a.ComponentType != 5126 {
		return nil, 0, fmt.Errorf("glb: accessor %d is not float", i)
	}
	b, stride, err := f.view(a.BufferView)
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

// primitive reads one primitive: positions, UVs, indices and normals (the
// file's, or smooth ones computed from the triangles when it has none).
func (f *glbFile) primitive(prim gltfPrim) (*Scan, error) {
	pi, ok := prim.Attributes["POSITION"]
	if !ok {
		return nil, errors.New("glb: no POSITION")
	}
	pos, nv, err := f.floats(pi, 3)
	if err != nil {
		return nil, err
	}
	s := &Scan{Pos: make([][3]float32, nv), UV: make([][2]float32, nv), Normal: make([][3]float32, nv)}
	for i := range nv {
		s.Pos[i] = [3]float32{pos[3*i], pos[3*i+1], pos[3*i+2]}
	}
	if ti, ok := prim.Attributes["TEXCOORD_0"]; ok {
		uv, n, err := f.floats(ti, 2)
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
		if i < 0 || i >= len(f.doc.Accessors) {
			return nil, errors.New("glb: index accessor missing")
		}
		a := f.doc.Accessors[i]
		b, _, err := f.view(a.BufferView)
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

	if ni, ok := prim.Attributes["NORMAL"]; ok {
		nrm, n, err := f.floats(ni, 3)
		if err != nil {
			return nil, err
		}
		if n != nv {
			return nil, errors.New("glb: normal count differs from position count")
		}
		for i := range nv {
			s.Normal[i] = [3]float32{nrm[3*i], nrm[3*i+1], nrm[3*i+2]}
		}
		return s, nil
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
		s.Normal[i] = unit(n)
	}
	return s, nil
}

func unit(n [3]float32) [3]float32 {
	if l := float32(math.Sqrt(float64(n[0]*n[0] + n[1]*n[1] + n[2]*n[2]))); l > 0 {
		return [3]float32{n[0] / l, n[1] / l, n[2] / l}
	}
	return n
}

// LoadScan reads a binary glTF (GLB): the first primitive, plus its
// base-colour image. Kaiju's own loader rejects meshes without normals, so
// they are computed when the file has none.
// ponytail: first primitive only, no node transforms; enough for one scanned object.
func LoadScan(data []byte) (*Scan, error) {
	f, err := parseGLB(data)
	if err != nil {
		return nil, err
	}
	if len(f.doc.Meshes) == 0 || len(f.doc.Meshes[0].Primitives) == 0 {
		return nil, errors.New("glb: no mesh")
	}
	prim := f.doc.Meshes[0].Primitives[0]
	s, err := f.primitive(prim)
	if err != nil {
		return nil, err
	}
	inRange := func(i, n int) bool { return i >= 0 && i < n }
	doc := f.doc
	if prim.Material != nil && inRange(*prim.Material, len(doc.Materials)) {
		if bt := doc.Materials[*prim.Material].PBR.BaseColorTexture; bt != nil && inRange(bt.Index, len(doc.Textures)) {
			if src := doc.Textures[bt.Index].Source; inRange(src, len(doc.Images)) && doc.Images[src].BufferView != nil {
				if b, _, err := f.view(*doc.Images[src].BufferView); err == nil {
					s.BaseColor = b
				}
			}
		}
	}
	return s, nil
}

// mat4 is a column-major 4x4 matrix, as glTF stores them.
type mat4 [16]float64

var identity = mat4{1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1, 0, 0, 0, 0, 1}

func (a mat4) mul(b mat4) (c mat4) {
	for col := range 4 {
		for row := range 4 {
			for k := range 4 {
				c[col*4+row] += a[k*4+row] * b[col*4+k]
			}
		}
	}
	return c
}

// LoadNodeMeshes returns every mesh node of the default scene by node name,
// with all its primitives merged and baked into world space (positions,
// normals, and the winding when the transform mirrors).
// ponytail: nodes must use "matrix", as Sketchfab exports do; TRS nodes are refused.
func LoadNodeMeshes(data []byte) (map[string]Mesh, error) {
	f, err := parseGLB(data)
	if err != nil {
		return nil, err
	}
	doc := f.doc
	if doc.Scene < 0 || doc.Scene >= len(doc.Scenes) {
		return nil, errors.New("glb: no scene")
	}
	out := map[string]Mesh{}
	seen := map[int]bool{}
	var walk func(n int, parent mat4) error
	walk = func(n int, parent mat4) error {
		if n < 0 || n >= len(doc.Nodes) || seen[n] {
			return fmt.Errorf("glb: bad or repeated node %d", n)
		}
		seen[n] = true
		node := doc.Nodes[n]
		if node.Translation != nil || node.Rotation != nil || node.Scale != nil {
			return fmt.Errorf("glb: node %q uses TRS, only matrix is supported", node.Name)
		}
		world := parent
		if len(node.Matrix) == 16 {
			world = parent.mul(mat4(node.Matrix))
		}
		if node.Mesh != nil {
			if *node.Mesh < 0 || *node.Mesh >= len(doc.Meshes) {
				return fmt.Errorf("glb: node %q has no mesh %d", node.Name, *node.Mesh)
			}
			var m Mesh
			for _, prim := range doc.Meshes[*node.Mesh].Primitives {
				s, err := f.primitive(prim)
				if err != nil {
					return err
				}
				m.add(bake(s, world))
			}
			out[node.Name] = m
		}
		for _, c := range node.Children {
			if err := walk(c, world); err != nil {
				return err
			}
		}
		return nil
	}
	for _, n := range doc.Scenes[doc.Scene].Nodes {
		if err := walk(n, identity); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// bake transforms a primitive by m. Normals go through the cofactor matrix
// (the inverse transpose times the determinant), and a mirroring m flips
// the triangles so they still face their normals.
func bake(s *Scan, m mat4) Mesh {
	at := func(r, c int) float64 { return m[c*4+r] }
	var cof [3][3]float64
	for r := range 3 {
		for c := range 3 {
			r1, r2, c1, c2 := (r+1)%3, (r+2)%3, (c+1)%3, (c+2)%3
			cof[r][c] = at(r1, c1)*at(r2, c2) - at(r1, c2)*at(r2, c1)
		}
	}
	det := at(0, 0)*cof[0][0] + at(0, 1)*cof[0][1] + at(0, 2)*cof[0][2]
	sign := 1.0
	if det < 0 {
		sign = -1
	}
	out := Mesh{Pos: make([][3]float32, len(s.Pos)), Normal: make([][3]float32, len(s.Pos)), Index: append([]uint32(nil), s.Index...)}
	for i, p := range s.Pos {
		n := s.Normal[i]
		for r := range 3 {
			out.Pos[i][r] = float32(at(r, 0)*float64(p[0]) + at(r, 1)*float64(p[1]) + at(r, 2)*float64(p[2]) + at(r, 3))
			out.Normal[i][r] = float32(sign * (cof[r][0]*float64(n[0]) + cof[r][1]*float64(n[1]) + cof[r][2]*float64(n[2])))
		}
		out.Normal[i] = unit(out.Normal[i])
	}
	if det < 0 {
		for t := 0; t+2 < len(out.Index); t += 3 {
			out.Index[t+1], out.Index[t+2] = out.Index[t+2], out.Index[t+1]
		}
	}
	return out
}
