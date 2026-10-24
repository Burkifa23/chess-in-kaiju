package main

// Procedural piece meshes, pure Go so they are tested without a GPU.
// Round pieces are surfaces of revolution (Lathe) of a 2D profile; the
// knight's head and the king's cross are extruded silhouettes. Triangles are
// counter-clockwise seen from outside, matching Kaiju's front face.

import (
	"fmt"
	"math"
)

// Mesh is an indexed triangle mesh with per-vertex normals.
type Mesh struct {
	Pos    [][3]float32
	Normal [][3]float32
	Index  []uint32
}

func (m *Mesh) add(o Mesh) {
	base := uint32(len(m.Pos))
	m.Pos = append(m.Pos, o.Pos...)
	m.Normal = append(m.Normal, o.Normal...)
	for _, i := range o.Index {
		m.Index = append(m.Index, base+i)
	}
}

// Lathe revolves profile, a list of (radius, height) points running from the
// bottom of the axis out, up and back to the axis, around the y axis in segs
// steps. Each profile segment is its own band of vertices; where two segments
// meet at a gentle bend (an arc) their normals are averaged so curves look
// round, while sharper corners stay creased. Around the axis normals are smooth.
func Lathe(profile [][2]float32, segs int) Mesh {
	// Outward 2D normal of each segment: the profile runs counter-clockwise,
	// so outward is to its right.
	seg := make([][2]float32, len(profile)-1)
	for k := range seg {
		dr, dy := profile[k+1][0]-profile[k][0], profile[k+1][1]-profile[k][1]
		l := float32(math.Hypot(float64(dr), float64(dy)))
		seg[k] = [2]float32{dy / l, -dr / l}
	}
	// smooth is the normal at profile point k seen from segment s.
	smooth := func(s, k int) [2]float32 {
		o := s - 1 // the other segment at point k: before s at its start, after s at its end
		if k > s {
			o = s + 1
		}
		if o < 0 || o >= len(seg) || seg[s][0]*seg[o][0]+seg[s][1]*seg[o][1] < smoothCos {
			return seg[s]
		}
		r, y := seg[s][0]+seg[o][0], seg[s][1]+seg[o][1]
		l := float32(math.Hypot(float64(r), float64(y)))
		return [2]float32{r / l, y / l}
	}
	var m Mesh
	for k := range seg {
		a, b := profile[k], profile[k+1]
		base := uint32(len(m.Pos))
		for i, p := range [][2]float32{a, b} {
			n := smooth(k, k+i)
			for j := 0; j <= segs; j++ {
				s, c := math.Sincos(2 * math.Pi * float64(j%segs) / float64(segs)) // j%segs: the seam matches exactly
				cs, sn := float32(c), float32(s)
				m.Pos = append(m.Pos, [3]float32{p[0] * cs, p[1], p[0] * sn})
				m.Normal = append(m.Normal, [3]float32{n[0] * cs, n[1], n[0] * sn})
			}
		}
		ring := uint32(segs + 1)
		for j := uint32(0); j < uint32(segs); j++ {
			a0, a1, b0, b1 := base+j, base+j+1, base+ring+j, base+ring+j+1
			if a[0] != 0 { // on the axis this triangle collapses
				m.Index = append(m.Index, a0, b0, a1)
			}
			if b[0] != 0 {
				m.Index = append(m.Index, a1, b0, b1)
			}
		}
	}
	return m
}

// smoothCos is the cosine of the largest bend Lathe smooths over: 40 degrees.
var smoothCos = float32(math.Cos(40 * math.Pi / 180))

// Extrude turns a counter-clockwise, simple polygon in the x-y plane into a
// flat-shaded prism depth thick, centred on z=0.
func Extrude(poly [][2]float32, depth float32) Mesh {
	var m Mesh
	h := depth / 2
	n := len(poly)
	tris := triangulate(poly)
	for _, side := range []float32{h, -h} {
		base := uint32(len(m.Pos))
		for _, p := range poly {
			m.Pos = append(m.Pos, [3]float32{p[0], p[1], side})
			m.Normal = append(m.Normal, [3]float32{0, 0, side / h})
		}
		for i := 0; i < len(tris); i += 3 {
			a, b, c := base+uint32(tris[i]), base+uint32(tris[i+1]), base+uint32(tris[i+2])
			if side < 0 {
				b, c = c, b // the back cap faces -z
			}
			m.Index = append(m.Index, a, b, c)
		}
	}
	for i := range n {
		p, q := poly[i], poly[(i+1)%n]
		dx, dy := q[0]-p[0], q[1]-p[1]
		l := float32(math.Hypot(float64(dx), float64(dy)))
		nrm := [3]float32{dy / l, -dx / l, 0}
		base := uint32(len(m.Pos))
		for _, v := range [][3]float32{{p[0], p[1], -h}, {q[0], q[1], -h}, {q[0], q[1], h}, {p[0], p[1], h}} {
			m.Pos = append(m.Pos, v)
			m.Normal = append(m.Normal, nrm)
		}
		m.Index = append(m.Index, base, base+1, base+2, base, base+2, base+3)
	}
	return m
}

// triangulate ear-clips a counter-clockwise simple polygon into index triples.
func triangulate(p [][2]float32) []int {
	cross := func(a, b, c [2]float32) float32 { return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0]) }
	idx := make([]int, len(p))
	for i := range idx {
		idx[i] = i
	}
	var out []int
	for len(idx) > 3 {
		n, clipped := len(idx), false
		for i := range idx {
			a, b, c := idx[(i+n-1)%n], idx[i], idx[(i+1)%n]
			if cross(p[a], p[b], p[c]) <= 0 {
				continue // reflex corner
			}
			ear := true
			for _, j := range idx {
				if j != a && j != b && j != c && cross(p[a], p[b], p[j]) >= 0 && cross(p[b], p[c], p[j]) >= 0 && cross(p[c], p[a], p[j]) >= 0 {
					ear = false
					break
				}
			}
			if ear {
				out = append(out, a, b, c)
				idx = append(idx[:i], idx[i+1:]...)
				clipped = true
				break
			}
		}
		if !clipped {
			panic("triangulate: polygon is not simple and counter-clockwise")
		}
	}
	return append(out, idx...)
}

// arc is the profile of a ball of radius r centred on the axis at height cy,
// from angle from (degrees, 0 = outward) up to the top of the axis.
func arc(cy, r, from float32, steps int) [][2]float32 {
	var out [][2]float32
	for i := range steps {
		a := float64(from) + (90-float64(from))*float64(i)/float64(steps)
		s, c := math.Sincos(a * math.Pi / 180)
		out = append(out, [2]float32{r * float32(c), cy + r*float32(s)})
	}
	return append(out, [2]float32{0, cy + r})
}

func join(parts ...[][2]float32) (out [][2]float32) {
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

// base is the shared foot of every piece.
func base(r float32) [][2]float32 {
	return [][2]float32{{0, 0}, {r, 0}, {r, 0.06}, {r * 0.85, 0.1}}
}

const latheSegs = 32

// pieceProfiles are (radius, height) outlines; a square is 1 unit wide.
// Tune them by eye: they are the whole look of the set.
var pieceProfiles = map[byte][][2]float32{
	'p': join(base(0.3), [][2]float32{{0.13, 0.16}, {0.09, 0.3}, {0.16, 0.32}, {0.16, 0.34}, {0.08, 0.36}}, arc(0.45, 0.11, -50, 12)),
	'r': join(base(0.32), [][2]float32{{0.2, 0.16}, {0.17, 0.5}, {0.24, 0.54}, {0.24, 0.7}, {0.17, 0.7}, {0.17, 0.64}, {0, 0.64}}),
	'b': join(base(0.31), [][2]float32{{0.12, 0.2}, {0.09, 0.5}, {0.17, 0.53}, {0.09, 0.56}, {0.13, 0.64}, {0.12, 0.76}, {0.03, 0.86}, {0.05, 0.88}}, arc(0.9, 0.035, -30, 4)),
	'q': join(base(0.33), [][2]float32{{0.15, 0.2}, {0.1, 0.6}, {0.2, 0.64}, {0.11, 0.68}, {0.14, 0.75}, {0.22, 0.92}, {0.18, 0.94}, {0.1, 0.9}, {0.06, 0.96}}, arc(1.01, 0.05, -60, 6)),
	'k': join(base(0.34), [][2]float32{{0.16, 0.2}, {0.11, 0.66}, {0.21, 0.7}, {0.12, 0.74}, {0.17, 0.9}, {0.12, 0.96}, {0, 0.96}}),
	'n': join(base(0.32), [][2]float32{{0.2, 0.14}, {0, 0.14}}),
}

// Extruded silhouettes, counter-clockwise, seen from +z. Each starts just
// inside its lathe body so no edge of one lies on the other.
var (
	knightHead = [][2]float32{
		{-0.2, 0.12}, {0.2, 0.12}, {0.2, 0.4}, {0.16, 0.6}, {0.1, 0.74}, {0.02, 0.82}, {0, 0.9},
		{-0.05, 0.8}, {-0.15, 0.72}, {-0.27, 0.55}, {-0.26, 0.48}, {-0.14, 0.47}, {-0.06, 0.42},
		{-0.14, 0.3}, {-0.2, 0.2},
	}
	kingCross = [][2]float32{
		{-0.03, 0.94}, {0.03, 0.94}, {0.03, 1.08}, {0.1, 1.08}, {0.1, 1.14}, {0.03, 1.14},
		{0.03, 1.22}, {-0.03, 1.22}, {-0.03, 1.14}, {-0.1, 1.14}, {-0.1, 1.08}, {-0.03, 1.08},
	}
)

// PieceMesh builds the mesh for piece letter p (lower case), base at y=0.
func PieceMesh(p byte) Mesh {
	m := Lathe(pieceProfiles[p], latheSegs)
	switch p {
	case 'n':
		m.add(Extrude(knightHead, 0.22))
	case 'k':
		m.add(Extrude(kingCross, 0.08))
	}
	return m
}

// PieceParts is a piece from the chess_pieces.glb set: the body, tinted per
// side, and the felt base under it.
type PieceParts struct{ Body, Base Mesh }

// GLBPieces takes the six pieces out of chess_pieces.glb (nodes named like
// "Pawn_Plastic_0" and "Pawn_Velvet_0"), stands each on y=0 centred on the
// origin, and scales the set as one so its widest piece spans pieceWidth.
func GLBPieces(data []byte) (map[byte]PieceParts, error) {
	ms, err := LoadNodeMeshes(data)
	if err != nil {
		return nil, err
	}
	out := map[byte]PieceParts{}
	var widest float32
	type box struct{ lo, hi [3]float32 }
	boxes := map[byte]box{}
	for p, name := range map[byte]string{'p': "Pawn", 'n': "Knight", 'b': "Bishop", 'r': "Rook", 'q': "Queen", 'k': "King"} {
		pp := PieceParts{Body: ms[name+"_Plastic_0"], Base: ms[name+"_Velvet_0"]}
		if len(pp.Body.Index) == 0 || len(pp.Base.Index) == 0 {
			return nil, fmt.Errorf("pieces: %s body or base missing", name)
		}
		b := box{[3]float32{math.MaxFloat32, math.MaxFloat32, math.MaxFloat32}, [3]float32{-math.MaxFloat32, -math.MaxFloat32, -math.MaxFloat32}}
		for _, m := range []Mesh{pp.Body, pp.Base} {
			for _, v := range m.Pos {
				for d := range 3 {
					b.lo[d], b.hi[d] = min(b.lo[d], v[d]), max(b.hi[d], v[d])
				}
			}
		}
		widest = max(widest, b.hi[0]-b.lo[0], b.hi[2]-b.lo[2])
		out[p], boxes[p] = pp, b
	}
	s := pieceWidth / widest
	for p, pp := range out {
		b := boxes[p]
		origin := [3]float32{(b.lo[0] + b.hi[0]) / 2, b.lo[1], (b.lo[2] + b.hi[2]) / 2}
		for _, m := range []Mesh{pp.Body, pp.Base} {
			for i, v := range m.Pos { // the slices are shared with out[p], so this edits in place
				m.Pos[i] = [3]float32{(v[0] - origin[0]) * s, (v[1] - origin[1]) * s, (v[2] - origin[2]) * s}
			}
			if signedVolume(m) < 0 { // wound inside out for a double-sided material: Kaiju culls back faces
				for t := 0; t+2 < len(m.Index); t += 3 {
					m.Index[t+1], m.Index[t+2] = m.Index[t+2], m.Index[t+1]
				}
				for i, n := range m.Normal {
					m.Normal[i] = [3]float32{-n[0], -n[1], -n[2]}
				}
			}
		}
	}
	return out, nil
}

// pieceWidth is the widest piece's footprint, in squares.
const pieceWidth = 0.8

// signedVolume is positive for a closed mesh whose triangles face outward.
func signedVolume(m Mesh) (v float64) {
	for i := 0; i+2 < len(m.Index); i += 3 {
		a, b, c := m.Pos[m.Index[i]], m.Pos[m.Index[i+1]], m.Pos[m.Index[i+2]]
		v += float64(a[0]*(b[1]*c[2]-b[2]*c[1])+a[1]*(b[2]*c[0]-b[0]*c[2])+a[2]*(b[0]*c[1]-b[1]*c[0])) / 6
	}
	return v
}
