package main

import (
	"fmt"
	"math"
	"os"
	"testing"
)

func sub(a, b [3]float32) [3]float32 { return [3]float32{a[0] - b[0], a[1] - b[1], a[2] - b[2]} }
func dot(a, b [3]float32) float32    { return a[0]*b[0] + a[1]*b[1] + a[2]*b[2] }
func cross(a, b [3]float32) [3]float32 {
	return [3]float32{a[1]*b[2] - a[2]*b[1], a[2]*b[0] - a[0]*b[2], a[0]*b[1] - a[1]*b[0]}
}

// checkSolid asserts m is a closed, consistently wound, outward-facing solid:
// every edge (by position) is shared by exactly two triangles in opposite
// directions, the signed volume is positive, and each vertex normal is a unit
// vector on the front side of its triangle.
func checkSolid(t *testing.T, name string, m Mesh) {
	t.Helper()
	if len(m.Pos) != len(m.Normal) || len(m.Index)%3 != 0 || len(m.Index) == 0 {
		t.Fatalf("%s: %d pos, %d normals, %d indexes", name, len(m.Pos), len(m.Normal), len(m.Index))
	}
	r := func(x float32) int { return int(math.Round(float64(x) * 1e4)) } // also folds -0 into 0
	key := func(p [3]float32) string { return fmt.Sprint(r(p[0]), r(p[1]), r(p[2])) }
	edges := map[[2]string]int{}
	var vol float64
	for i := 0; i < len(m.Index); i += 3 {
		a, b, c := m.Pos[m.Index[i]], m.Pos[m.Index[i+1]], m.Pos[m.Index[i+2]]
		face := cross(sub(b, a), sub(c, a))
		if dot(face, face) < 1e-12 {
			t.Fatalf("%s: degenerate triangle %d", name, i/3)
		}
		vol += float64(dot(a, cross(b, c))) / 6
		for _, v := range m.Index[i : i+3] {
			n := m.Normal[v]
			if l := dot(n, n); math.Abs(float64(l)-1) > 1e-3 {
				t.Fatalf("%s: normal %v not unit", name, n)
			}
			if dot(n, face) <= 0 {
				t.Fatalf("%s: triangle %d normal %v disagrees with winding %v", name, i/3, n, face)
			}
		}
		ks := [3]string{key(a), key(b), key(c)}
		for j := range 3 {
			edges[[2]string{ks[j], ks[(j+1)%3]}]++
		}
	}
	for e, n := range edges {
		if n != 1 || edges[[2]string{e[1], e[0]}] != 1 {
			t.Fatalf("%s: edge %v used %d times, reverse %d: not closed", name, e, n, edges[[2]string{e[1], e[0]}])
		}
	}
	if vol <= 0 {
		t.Fatalf("%s: signed volume %v, want > 0 (outward)", name, vol)
	}
}

func TestLatheIsClosedSolid(t *testing.T) {
	// A cylinder: axis point, rim, rim, axis point.
	m := Lathe([][2]float32{{0, 0}, {0.5, 0}, {0.5, 1}, {0, 1}}, 12)
	checkSolid(t, "cylinder", m)
	// Three bands of 12 segments, each band a ring pair of 13 vertices (seam duplicated).
	if len(m.Pos) != 3*2*13 {
		t.Fatalf("vertices = %d", len(m.Pos))
	}
	// Two caps of 12 triangles and one side of 24.
	if len(m.Index) != 3*(12+24+12) {
		t.Fatalf("indexes = %d", len(m.Index))
	}
	want := math.Pi * 0.25 * math.Sin(2*math.Pi/12) * 12 / (2 * math.Pi) // 12-gon area × height 1
	if v := volume(m); math.Abs(v-want) > 1e-3 {
		t.Fatalf("volume %v, want %v", v, want)
	}
}

func TestExtrudeIsClosedSolid(t *testing.T) {
	// A non-convex L shape, counter-clockwise.
	l := [][2]float32{{0, 0}, {1, 0}, {1, 0.4}, {0.4, 0.4}, {0.4, 1}, {0, 1}}
	m := Extrude(l, 0.3)
	checkSolid(t, "L", m)
	if v := volume(m); math.Abs(v-0.64*0.3) > 1e-4 {
		t.Fatalf("volume %v", v)
	}
	// Both caps (n-2 triangles each) plus a quad per side; flat shading, 4 vertices per side.
	if len(m.Index) != 3*(2*4+2*6) || len(m.Pos) != 2*6+4*6 {
		t.Fatalf("%d indexes, %d vertices", len(m.Index), len(m.Pos))
	}
}

func TestPieceMeshes(t *testing.T) {
	for _, p := range "pnbrqk" {
		m := PieceMesh(byte(p))
		checkSolid(t, string(p), m)
		var top, rad float32
		for _, v := range m.Pos {
			top, rad = max(top, v[1]), max(rad, float32(math.Hypot(float64(v[0]), float64(v[2]))))
		}
		if rad > 0.45 || top < 0.4 || top > 1.4 {
			t.Errorf("%c: height %.2f radius %.2f, must fit a square", p, top, rad)
		}
	}
	h := func(p byte) (top float32) {
		for _, v := range PieceMesh(p).Pos {
			top = max(top, v[1])
		}
		return top
	}
	if !(h('p') < h('r') && h('r') < h('b') && h('b') < h('q') && h('q') < h('k')) {
		t.Error("pieces should rise pawn < rook < bishop < queen < king")
	}
}

func volume(m Mesh) float64 { return signedVolume(m) }

func TestLatheSmoothsGentleBendsOnly(t *testing.T) {
	// A ball (gentle bends) on a cylinder (a 90° crease at the rim).
	m := Lathe(join([][2]float32{{0, 0}, {0.3, 0}, {0.3, 0.2}}, arc(0.4, 0.2, -60, 12)), 16)
	checkSolid(t, "ball", m)
	ring := 2 * 17 // vertices per band
	// Across the arc (bands 3-14), band k's top ring and band k+1's bottom ring share a normal.
	for k := 3; k < 14; k++ {
		if a, b := m.Normal[k*ring+17], m.Normal[(k+1)*ring]; a != b {
			t.Fatalf("band %d: %v vs %v, ball not smooth", k, a, b)
		}
	}
	// At the bottom rim the floor faces down and the wall faces out.
	if a, b := m.Normal[17], m.Normal[ring]; a == b {
		t.Fatal("90° crease was smoothed")
	}
}

func TestGLBPieces(t *testing.T) {
	data, err := os.ReadFile("../../source/chess_pieces.glb")
	if err != nil {
		t.Skip("pieces not present:", err)
	}
	ps, err := GLBPieces(data)
	if err != nil {
		t.Fatal(err)
	}
	height := map[byte]float32{}
	for _, p := range []byte("pnbrqk") {
		lo, hi := [3]float32{1e9, 1e9, 1e9}, [3]float32{-1e9, -1e9, -1e9}
		for _, m := range []Mesh{ps[p].Body, ps[p].Base} {
			if len(m.Index) == 0 {
				t.Fatalf("%c: empty part", p)
			}
			// The file's bodies are wound inside out (made for a double-sided
			// material); Kaiju culls back faces, so they must face outward here.
			if v := volume(m); v <= 0 {
				t.Errorf("%c: part faces inward (volume %v)", p, v)
			}
			a, b, c := m.Pos[m.Index[0]], m.Pos[m.Index[1]], m.Pos[m.Index[2]]
			if dot(cross(sub(b, a), sub(c, a)), m.Normal[m.Index[0]]) <= 0 {
				t.Errorf("%c: normals disagree with winding", p)
			}
			for _, v := range m.Pos {
				for d := range 3 {
					lo[d], hi[d] = min(lo[d], v[d]), max(hi[d], v[d])
				}
			}
		}
		// Standing on y=0, centred on the square, narrower than it, upright.
		if math.Abs(float64(lo[1])) > 1e-3 || math.Abs(float64(lo[0]+hi[0])) > 0.02 || math.Abs(float64(lo[2]+hi[2])) > 0.02 {
			t.Errorf("%c: not centred on its base: %v..%v", p, lo, hi)
		}
		if hi[0]-lo[0] > 0.85 || hi[2]-lo[2] > 0.85 || hi[1] < hi[0]-lo[0] {
			t.Errorf("%c: does not fit a square upright: %v..%v", p, lo, hi)
		}
		height[p] = hi[1]
	}
	if !(height['p'] < height['r'] && height['r'] < height['q'] && height['b'] < height['q'] && height['q'] < height['k']) {
		t.Errorf("heights %v", height)
	}
}
