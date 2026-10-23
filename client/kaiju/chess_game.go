//go:build kaiju && !editor

// Chess in Kaiju client. This file only compiles inside the Kaiju engine
// source tree (see scripts/build-client.ps1). Everything that can be tested
// without a GPU lives in logic.go and netclient.go.
package main

import (
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strings"
	"time"

	"kaijuengine.com/bootstrap"
	"kaijuengine.com/engine"
	"kaijuengine.com/engine/assets"
	"kaijuengine.com/matrix"
	"kaijuengine.com/platform/hid"
	"kaijuengine.com/registry/shader_data_registry"
	"kaijuengine.com/rendering"
	"kaijuengine.com/rendering/loaders"
	"kaijuengine.com/rendering/textures"
)

// Calibration knobs for the Polycam scan backdrop. The scan is ~0.4 m across
// with its origin at the board centre; tune these by eye if it looks off.
const (
	scanFile  = "board_scan.glb"
	scanScale = 20.0  // 0.4 m * 20 = 8 world units, the size of the play board
	scanX     = -11.0 // placed beside the play board, not under it (its pieces are baked in)
	scanZ     = 0.0
	scanRotY  = 0.0 // degrees
)

const gameContentPath = "game_content"

var (
	lightSquare = matrix.NewColor(0.93, 0.85, 0.70, 1)
	darkSquare  = matrix.NewColor(0.45, 0.30, 0.20, 1)
	selectColor = matrix.NewColor(0.95, 0.85, 0.20, 1)
	targetColor = matrix.NewColor(0.35, 0.75, 0.35, 1)
	lastColor   = matrix.NewColor(0.80, 0.65, 0.35, 1)
	whitePiece  = matrix.NewColor(0.95, 0.92, 0.85, 1)
	blackPiece  = matrix.NewColor(0.13, 0.11, 0.10, 1)
)

// part is one primitive of a piece: a unit cube or a unit-diameter sphere,
// scaled and lifted. ponytail: pieces are primitive stacks; swap in real
// meshes once the scan is segmented into per-piece GLBs.
type part struct {
	sphere bool
	y      float32
	scale  matrix.Vec3
}

var pieceShapes = map[byte][]part{
	'p': {{false, 0.15, matrix.NewVec3(0.5, 0.3, 0.5)}, {true, 0.45, matrix.NewVec3(0.4, 0.4, 0.4)}},
	'n': {{false, 0.25, matrix.NewVec3(0.5, 0.5, 0.5)}, {false, 0.65, matrix.NewVec3(0.3, 0.35, 0.6)}},
	'b': {{false, 0.35, matrix.NewVec3(0.45, 0.7, 0.45)}, {true, 0.85, matrix.NewVec3(0.36, 0.45, 0.36)}},
	'r': {{false, 0.4, matrix.NewVec3(0.55, 0.8, 0.55)}},
	'q': {{false, 0.45, matrix.NewVec3(0.5, 0.9, 0.5)}, {true, 1.0, matrix.NewVec3(0.5, 0.5, 0.5)}},
	'k': {{false, 0.5, matrix.NewVec3(0.5, 1.0, 0.5)}, {false, 1.2, matrix.NewVec3(0.15, 0.4, 0.15)}},
}

type visual struct {
	parts  []*engine.Entity
	shapes []part
}

type Game struct {
	host     *engine.Host
	net      *Client
	mat      *rendering.Material
	tex      *rendering.Texture
	cube     *rendering.Mesh
	sphere   *rendering.Mesh
	squares  [64]*shader_data_registry.ShaderDataStandard
	pool     map[byte][]*visual
	sel      Selector
	color    string // "white", "black", or "" before a game starts
	queued   string // mode we asked for, re-sent after a reconnect
	tc       string
	state    Msg
	received time.Time
	notice   string
	shown    string // last window title, so SetTitle only runs on change
}

func (Game) PluginRegistry() []reflect.Type { return nil }

func (Game) ContentDatabase() (assets.Database, error) {
	return assets.NewFileDatabase(gameContentPath)
}

func (g *Game) Launch(host *engine.Host) {
	g.host = host
	g.pool = map[byte][]*visual{}
	g.tc = envOr("KAIJU_CHESS_TC", "5+3")

	var err error
	if g.mat, err = host.MaterialCache().Material(assets.MaterialDefinitionBasic); err != nil {
		panic("basic material missing: run scripts/build-client.ps1 so game_content is populated")
	}
	if g.tex, err = host.TextureCache().Texture(assets.TextureSquare, textures.TextureFilterLinear); err != nil {
		panic("square texture missing: run scripts/build-client.ps1 so game_content is populated")
	}
	g.cube = rendering.NewMeshCube(host.MeshCache())
	g.sphere = rendering.NewMeshSphere(host.MeshCache(), 0.5, 16, 16)

	for sq := range 64 {
		e := g.newEntity(g.cube, g.tex, &g.squares[sq])
		x, z := SquareCenter(sq, false)
		e.Transform.SetPosition(matrix.NewVec3(x, -0.05, z))
		e.Transform.SetScale(matrix.NewVec3(SquareSize, 0.1, SquareSize))
	}
	g.loadScan()

	host.Cameras.Primary.Camera.SetPositionAndLookAt(matrix.NewVec3(0, 9, 9), matrix.NewVec3(0, 0, 0.5))

	g.net = NewClient(envOr("KAIJU_CHESS_ADDR", "127.0.0.1:7777"))
	go g.net.Run()
	host.OnClose.Add(g.net.Stop)
	host.Updater.AddUpdate(g.update)
	g.notice = "press A to play the AI, P to find a human opponent"
	g.render()
}

// newEntity creates an entity drawn with mesh and a fresh colourable shader instance.
func (g *Game) newEntity(mesh *rendering.Mesh, tex *rendering.Texture, sd **shader_data_registry.ShaderDataStandard) *engine.Entity {
	e := engine.NewEntity(g.host.WorkGroup())
	data := shader_data_registry.Create("basic").(*shader_data_registry.ShaderDataStandard)
	*sd = data
	g.host.Drawings.AddDrawing(rendering.Drawing{
		Material:   g.mat.CreateInstance([]*rendering.Texture{tex}),
		Mesh:       mesh,
		ShaderData: data,
		Transform:  &e.Transform,
		ViewCuller: &g.host.Cameras.Primary,
	})
	return e
}

// loadScan draws the Polycam scan as static scenery. A missing or broken
// scan is logged and skipped; the game is playable without it.
func (g *Game) loadScan() {
	res, err := loaders.GLTF(scanFile, g.host.AssetDatabase())
	if err != nil || len(res.Meshes) == 0 {
		slog.Warn("board scan not loaded", "file", scanFile, "err", err)
		return
	}
	m := res.Meshes[0]
	tex := g.tex
	for kind, key := range m.Textures {
		k := strings.ToLower(kind)
		if data, ok := res.TextureBytes[key]; ok && (strings.Contains(k, "base") || strings.Contains(k, "diffuse") || strings.Contains(k, "albedo")) {
			if t, err := g.host.TextureCache().InsertImageTexture(key, data, textures.TextureFilterLinear); err == nil {
				tex = t
			} else {
				slog.Warn("scan texture not decoded", "err", err)
			}
		}
	}
	mesh := g.host.MeshCache().Mesh("board_scan", m.Verts, m.Indexes)
	g.host.MeshCache().AddMesh(mesh)
	var sd *shader_data_registry.ShaderDataStandard
	e := g.newEntity(mesh, tex, &sd)
	sd.Color = matrix.ColorWhite()
	e.Transform.SetPosition(matrix.NewVec3(scanX, 0, scanZ))
	e.Transform.SetRotation(matrix.NewVec3(0, scanRotY, 0))
	e.Transform.SetScale(matrix.NewVec3(scanScale, scanScale, scanScale))
}

func (g *Game) update(float64) {
	for {
		select {
		case m := <-g.net.Inbox:
			g.receive(m)
			continue
		default:
		}
		break
	}
	g.input()
	if t := g.title(); t != g.shown {
		g.shown = t
		g.host.Window.SetTitle(t)
	}
}

// reset forgets the current game, e.g. when the server no longer has it.
func (g *Game) reset(notice string) {
	g.color, g.queued, g.state = "", "", Msg{}
	g.sel.SetLegal(nil)
	g.notice = notice
	g.render()
}

func (g *Game) receive(m Msg) {
	switch m.T {
	case "welcome":
		if g.queued != "" && g.color == "" { // reconnected while waiting in the queue
			g.net.Send(Msg{T: "queue", Mode: g.queued, TC: g.tc})
		}
		g.notice = ""
	case "session_lost":
		g.reset("the server lost our game (restart?). A = AI, P = human")
	case "offline":
		g.notice = "connection lost, reconnecting..."
	case "queued":
		g.notice = "waiting for an opponent..."
	case "start":
		g.color, g.notice = m.Color, ""
	case "error":
		if m.Msg == "not in a game" {
			g.reset("that game is over. A = AI, P = human")
			return
		}
		g.notice = m.Msg
	case "state":
		if m.Err != "" {
			g.notice = m.Err
		}
		g.state, g.received = m, time.Now()
		if m.Status != "playing" {
			g.color, g.queued = "", ""
			g.notice = fmt.Sprintf("game over: %s (%s). A = AI, P = human", m.Status, m.Result)
		}
		if g.myTurn() {
			g.sel.SetLegal(m.Legal)
		} else {
			g.sel.SetLegal(nil)
		}
		g.render()
	}
}

func (g *Game) myTurn() bool {
	return g.state.Status == "playing" && g.color == [2]string{"white", "black"}[g.state.Turn&1]
}

func (g *Game) input() {
	kb, mouse := &g.host.Window.Keyboard, &g.host.Window.Mouse
	switch {
	case kb.KeyDown(hid.KeyboardKeyA) && g.color == "":
		g.queue("ai")
	case kb.KeyDown(hid.KeyboardKeyP) && g.color == "":
		g.queue("pvp")
	case kb.KeyDown(hid.KeyboardKeyR) && g.color != "":
		g.net.Send(Msg{T: "resign"})
	case kb.KeyDown(hid.KeyboardKeyD) && g.color != "":
		if g.state.DrawOffer != "" && g.state.DrawOffer != g.color {
			g.net.Send(Msg{T: "draw_accept"})
		} else {
			g.net.Send(Msg{T: "draw_offer"})
		}
	}
	if !mouse.Pressed(hid.MouseButtonLeft) || !g.myTurn() {
		return
	}
	// Same cursor convention as Kaiju's editor camera for a full-window view
	// (editor_controls/editor_camera.go mousePosition): Mouse.Position() as-is.
	hit, ok := g.host.Cameras.Primary.Camera.TryPlaneHit(mouse.Position(), matrix.Vec3Zero(), matrix.Vec3Up())
	if !ok {
		return
	}
	sq, ok := SquareAt(hit.X(), hit.Z(), g.flipped())
	if !ok {
		return
	}
	if mv, done := g.sel.Click(sq); done {
		g.net.Send(Msg{T: "move", UCI: mv})
	}
	g.render()
}

func (g *Game) queue(mode string) {
	g.queued = mode
	g.notice = "joining..."
	g.net.Send(Msg{T: "queue", Mode: mode, TC: g.tc})
}

func (g *Game) flipped() bool { return g.color == "black" }

// render repaints squares and repositions pieces from the latest state.
func (g *Game) render() {
	flip := g.flipped()
	targets := map[int]bool{}
	for _, t := range g.sel.Targets() {
		targets[t] = true
	}
	last := map[int]bool{}
	if l := g.state.Last; len(l) >= 4 {
		last[int(l[1]-'1')*8+int(l[0]-'a')] = true
		last[int(l[3]-'1')*8+int(l[2]-'a')] = true
	}
	for sq := range 64 {
		// Squares are fixed in world space; with a flipped view the square
		// drawn at index sq's position is the board square mirrored.
		board := sq
		if flip {
			board = 63 - sq
		}
		c := lightSquare
		if (board>>3+board&7)%2 == 0 {
			c = darkSquare
		}
		switch {
		case board == g.sel.Selected():
			c = selectColor
		case targets[board]:
			c = targetColor
		case last[board]:
			c = lastColor
		}
		g.squares[sq].Color = c
	}

	board, err := ParsePlacement(g.state.FEN)
	if err != nil {
		board, _ = ParsePlacement("8/8/8/8/8/8/8/8 w - - 0 1")
	}
	used := map[byte]int{}
	for sq, ch := range board {
		if ch == 0 {
			continue
		}
		vs := g.pool[ch]
		if used[ch] == len(vs) {
			vs = append(vs, g.newVisual(ch))
			g.pool[ch] = vs
		}
		v := vs[used[ch]]
		used[ch]++
		x, z := SquareCenter(sq, flip)
		for i, e := range v.parts {
			e.Transform.SetPosition(matrix.NewVec3(x, v.shapes[i].y, z))
			e.Transform.SetScale(v.shapes[i].scale)
		}
	}
	for ch, vs := range g.pool { // hide pieces no longer on the board
		for _, v := range vs[used[ch]:] {
			for _, e := range v.parts {
				e.Transform.SetScale(matrix.Vec3Zero())
			}
		}
	}
}

func (g *Game) newVisual(ch byte) *visual {
	lower := ch | 0x20
	col := whitePiece
	if ch == lower {
		col = blackPiece
	}
	v := &visual{shapes: pieceShapes[lower]}
	for _, p := range v.shapes {
		mesh := g.cube
		if p.sphere {
			mesh = g.sphere
		}
		var sd *shader_data_registry.ShaderDataStandard
		e := g.newEntity(mesh, g.tex, &sd)
		sd.Color = col
		v.parts = append(v.parts, e)
	}
	return v
}

// title is the HUD. ponytail: window title instead of an in-game UI panel.
func (g *Game) title() string {
	s := g.state
	if s.FEN == "" {
		return "Chess in Kaiju | " + g.notice
	}
	w, b := s.WhiteMs, s.BlackMs
	if s.Status == "playing" { // interpolate the running clock between server updates
		el := time.Since(g.received).Milliseconds()
		if s.Turn == 0 {
			w = max(w-el, 0)
		} else {
			b = max(b-el, 0)
		}
	}
	turn := "white to move"
	if s.Turn == 1 {
		turn = "black to move"
	}
	if g.myTurn() {
		turn = "your move"
	}
	draw := ""
	if s.DrawOffer != "" && s.DrawOffer != g.color {
		draw = " | draw offered: D to accept"
	}
	return fmt.Sprintf("Chess in Kaiju | you: %s | white %s  black %s | %s%s | %s",
		orDash(g.color), clock(w), clock(b), turn, draw, g.notice)
}

func clock(ms int64) string { return fmt.Sprintf("%d:%02d", ms/60000, ms/1000%60) }

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getGame() bootstrap.GameInterface { return &Game{} }
