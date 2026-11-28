//go:build kaiju && !editor

// Chess in Kaiju client. This file only compiles inside the Kaiju engine
// source tree (see scripts/build-client.ps1). Everything that can be tested
// without a GPU lives in the other files (logic, hud, pieces, sound, netclient).
package main

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"chessinkaiju/server"

	"kaijuengine.com/bootstrap"
	"kaijuengine.com/engine"
	"kaijuengine.com/engine/assets"
	"kaijuengine.com/engine/ui"
	"kaijuengine.com/engine/ui/markup"
	"kaijuengine.com/engine/ui/markup/document"
	"kaijuengine.com/matrix"
	"kaijuengine.com/platform/audio"
	"kaijuengine.com/platform/hid"
	"kaijuengine.com/registry/shader_data_registry"
	"kaijuengine.com/rendering"
	"kaijuengine.com/rendering/textures"
)

// Calibration knobs for the Polycam scan backdrop. The scan is ~0.4 m across
// with its origin at the board centre; tune these by eye if it looks off.
const (
	scanFile   = "board_scan.glb"
	scanScale  = 20.0 // 0.4 m * 20 = 8 world units, the size of the play board
	scanX      = 0.0
	scanZ      = -11.0              // behind the play board, not under it (its pieces are baked in)
	scanRotY   = -90.0              // degrees: turns the scan's white side toward the camera
	piecesFile = "chess_pieces.glb" // modelled pieces; without it the procedural ones are used
)

const (
	gameContentPath = "game_content"
	animDuration    = 150 * time.Millisecond
	startFEN        = "rnbqkbnr/pppppppp/8/8/8/8/PPPPPPPP/RNBQKBNR w KQkq - 0 1"
)

var (
	lightSquare = matrix.NewColor(0.93, 0.85, 0.70, 1)
	darkSquare  = matrix.NewColor(0.45, 0.30, 0.20, 1)
	selectColor = matrix.NewColor(0.95, 0.85, 0.20, 1)
	targetColor = matrix.NewColor(0.35, 0.75, 0.35, 1)
	lastColor   = matrix.NewColor(0.80, 0.65, 0.35, 1)
	hintColor   = matrix.NewColor(0.35, 0.55, 0.90, 1)
	whitePiece  = matrix.NewColor(0.95, 0.92, 0.85, 1)
	blackPiece  = matrix.NewColor(0.13, 0.11, 0.10, 1)
	feltColor   = matrix.NewColor(0.10, 0.28, 0.16, 1)
)

// visual is one piece on the board: its body, and the felt base parented to
// it when the modelled set is loaded (nil for the procedural pieces).
type visual struct {
	e    *engine.Entity
	sd   *shader_data_registry.ShaderDataStandard
	base *shader_data_registry.ShaderDataStandard
}

// anim slides the piece that just moved to its square and fades the piece it took.
type anim struct {
	to         int // board square of the moved piece
	fromX      float32
	fromZ      float32
	start      time.Time
	ghost      *visual // the captured piece, nil if none
	ghostColor matrix.Color
}

type Game struct {
	host      *engine.Host
	net       *Client
	mat       *rendering.Material
	matFade   *rendering.Material // transparent, for captured pieces fading out
	tex       *rendering.Texture
	cube      *rendering.Mesh
	bodies    map[byte]*rendering.Mesh
	bases     map[byte]*rendering.Mesh // felt bases of the modelled set; empty with procedural pieces
	squares   [64]*shader_data_registry.ShaderDataStandard
	pool      map[byte][]*visual
	ghosts    map[byte]*visual
	at        [64]*visual // the visual standing on each board square, from render
	anim      *anim
	sel       Selector
	menu      Menu
	color     string // "white", "black", or "" when not in a game
	queued    string // mode we asked for, re-sent after a reconnect
	over      bool   // a game ended; the result panel shows until New game
	state     Msg
	received  time.Time
	notice    string
	keys      chan int    // key presses, from the input callback to update
	actions   chan string // HUD button clicks, from the UI threads to update
	hint      string      // best move from the last analysis, highlighted until the position changes
	resignAt  time.Time
	view      string  // menu sub-view: "", "login", "history", "replay", "join"
	account   string  // logged-in name, "" for a guest
	rating    float64 // the account's rating
	games     []GameInfo
	replay    *Replay     // the past game being stepped through, on the replay view
	players   string      // "alice vs bob, 1-0" for the replay
	orbit     Orbit       // the camera; right-drag turns it, the wheel zooms
	dragFrom  matrix.Vec2 // cursor at the last frame of a right-drag
	dragging  bool
	tokenFile string             // our own server's session token
	stopSrv   func()             // stops the built-in server; nil when KAIJU_CHESS_ADDR points elsewhere
	hosting   bool               // the built-in server is open to the Wi-Fi
	lan       string             // Wi-Fi line on the waiting screen
	lanHosts  []LANHost          // games found on the join screen
	lanFound  chan LANHost       // from the finder goroutine to update
	findStop  context.CancelFunc // stops looking for hosts
	lanStop   context.CancelFunc // stops answering joiners
	live      []GameInfo         // watch screen: games in progress
	watchID   string             // the game we spectate, "" if none; re-sent after a reconnect
	watching  string             // "alice vs bob, 5+3" for the HUD

	ui     ui.Manager
	doc    *document.Document
	hudKey string    // HUDData the document was built from, so it is rebuilt only on change
	clocks [2]string // texts in the clock labels
	mine   int64     // our clock last frame, for the low-time warning
	audio  *audio.Audio
	sounds map[Sound]*audio.AudioClip
}

func (Game) PluginRegistry() []reflect.Type { return nil }

func (Game) ContentDatabase() (assets.Database, error) {
	return assets.NewFileDatabase(gameContentPath)
}

func (g *Game) Launch(host *engine.Host) {
	g.host = host
	g.pool, g.ghosts = map[byte][]*visual{}, map[byte]*visual{}
	g.menu = NewMenu(envOr("KAIJU_CHESS_TC", "5+3"))

	var err error
	if g.mat, err = host.MaterialCache().Material(assets.MaterialDefinitionBasic); err != nil {
		panic("basic material missing: run scripts/build-client.ps1 so game_content is populated")
	}
	if g.matFade, err = host.MaterialCache().Material(assets.MaterialDefinitionBasicTransparent); err != nil {
		g.matFade = g.mat // captured pieces then vanish at the end instead of fading
	}
	if g.tex, err = host.TextureCache().Texture(assets.TextureSquare, textures.TextureFilterLinear); err != nil {
		panic("square texture missing: run scripts/build-client.ps1 so game_content is populated")
	}
	g.cube = rendering.NewMeshCube(host.MeshCache())
	g.loadPieces()

	for sq := range 64 {
		e := g.newEntity(g.mat, g.cube, g.tex, &g.squares[sq])
		x, z := SquareCenter(sq, false)
		e.Transform.SetPosition(matrix.NewVec3(x, -0.05, z))
		e.Transform.SetScale(matrix.NewVec3(SquareSize, 0.1, SquareSize))
	}
	g.loadScan()
	g.loadSounds()

	g.orbit = NewOrbit()
	g.aimCamera()
	host.RunOnMainThread(func() { host.Window.SetTitle("Chess in Kaiju") })
	g.ui.Init(host)

	addr := os.Getenv("KAIJU_CHESS_ADDR")
	if addr == "" {
		addr = localAddr
		g.stopSrv, _ = runServer(addr) // fails only if a server you run already has the port: the client uses that one
	}
	g.lanFound = make(chan LANHost, 8)
	host.OnClose.Add(func() {
		g.stopLAN()
		if g.stopSrv != nil {
			g.stopSrv()
		}
	})
	g.net = NewClient(addr)
	if os.Getenv("KAIJU_CHESS_TLS") == "1" { // Caddy's TLS port, e.g. KAIJU_CHESS_ADDR=chess.example.com:7443
		insecure := os.Getenv("KAIJU_CHESS_TLS_INSECURE") == "1"
		if insecure {
			slog.Warn("KAIJU_CHESS_TLS_INSECURE=1: the server certificate is not checked")
		}
		g.net.TLS = TLSConfig(g.net.addr, insecure)
	}
	g.tokenFile = "session.token" // so a restarted client rejoins its game
	if exe, err := os.Executable(); err == nil {
		g.tokenFile = filepath.Join(filepath.Dir(exe), "session.token") // next to the exe, wherever it is run from
	}
	g.net.TokenFile = g.tokenFile
	go g.net.Run()
	host.OnClose.Add(func() { g.net.Stop() }) // g.net changes when joining a Wi-Fi game
	// A tap shorter than a frame is stored as PressedAndReleased, which
	// Keyboard.KeyDown never reports; the callback sees every press.
	g.keys = make(chan int, 32)
	g.actions = make(chan string, 8)
	host.Window.Keyboard.AddKeyCallback(func(key int, st hid.KeyState) {
		if st == hid.KeyStateDown || st == hid.KeyStatePressedAndReleased {
			select {
			case g.keys <- key:
			default: // a burst of 32 unread presses: drop the rest
			}
		}
	})
	host.Updater.AddUpdate(g.update)
	g.render()
}

func toVerts(pos, normal [][3]float32, uv [][2]float32) []rendering.Vertex {
	verts := make([]rendering.Vertex, len(pos))
	for i := range verts {
		p, n := pos[i], normal[i]
		verts[i] = rendering.Vertex{
			Position: matrix.NewVec3(p[0], p[1], p[2]),
			Normal:   matrix.NewVec3(n[0], n[1], n[2]),
			Color:    matrix.ColorWhite(),
		}
		if uv != nil {
			verts[i].UV0 = matrix.NewVec2(uv[i][0], uv[i][1])
		}
	}
	return verts
}

// newEntity creates an entity drawn with mesh and a fresh colourable shader instance.
func (g *Game) newEntity(mat *rendering.Material, mesh *rendering.Mesh, tex *rendering.Texture, sd **shader_data_registry.ShaderDataStandard) *engine.Entity {
	e := engine.NewEntity(g.host.WorkGroup())
	data := shader_data_registry.Create("basic").(*shader_data_registry.ShaderDataStandard)
	*sd = data
	g.host.Drawings.AddDrawing(rendering.Drawing{
		Material:   mat.CreateInstance([]*rendering.Texture{tex}),
		Mesh:       mesh,
		ShaderData: data,
		Transform:  &e.Transform,
		ViewCuller: &g.host.Cameras.Primary,
	})
	return e
}

// loadScan draws the Polycam scan as static scenery. It is read with our own
// GLB reader (glb.go) because Kaiju's loader requires vertex normals and the
// scan has none. A missing or broken scan is logged and skipped; the game is
// playable without it.
func (g *Game) loadScan() {
	data, err := os.ReadFile(filepath.Join(gameContentPath, scanFile))
	if err != nil {
		slog.Warn("board scan not found", "file", scanFile, "err", err)
		return
	}
	scan, err := LoadScan(data)
	if err != nil {
		slog.Warn("board scan not loaded", "file", scanFile, "err", err)
		return
	}
	tex := g.tex
	if scan.BaseColor != nil {
		if t, err := g.host.TextureCache().InsertImageTexture("board_scan_albedo", scan.BaseColor, textures.TextureFilterLinear); err == nil {
			tex = t
		} else {
			slog.Warn("scan texture not decoded", "err", err)
		}
	}
	mesh := g.host.MeshCache().Mesh("board_scan", toVerts(scan.Pos, scan.Normal, scan.UV), scan.Index)
	g.host.MeshCache().AddMesh(mesh)
	var sd *shader_data_registry.ShaderDataStandard
	e := g.newEntity(g.mat, mesh, tex, &sd)
	sd.Color = matrix.ColorWhite()
	e.Transform.SetPosition(matrix.NewVec3(scanX, 0, scanZ))
	e.Transform.SetRotation(matrix.NewVec3(0, scanRotY, 0))
	e.Transform.SetScale(matrix.NewVec3(scanScale, scanScale, scanScale))
}

// loadPieces uploads the modelled set from chess_pieces.glb, or the
// procedural pieces (pieces.go) when the file is missing or unreadable.
func (g *Game) loadPieces() {
	g.bodies, g.bases = map[byte]*rendering.Mesh{}, map[byte]*rendering.Mesh{}
	upload := func(key string, m Mesh) *rendering.Mesh {
		mesh := g.host.MeshCache().Mesh(key, toVerts(m.Pos, m.Normal, nil), m.Index)
		g.host.MeshCache().AddMesh(mesh)
		return mesh
	}
	data, err := os.ReadFile(filepath.Join(gameContentPath, piecesFile))
	var set map[byte]PieceParts
	if err == nil {
		set, err = GLBPieces(data)
	}
	if err != nil {
		slog.Warn("modelled pieces not loaded, using procedural ones", "file", piecesFile, "err", err)
	}
	for _, p := range []byte("pnbrqk") {
		if pp, ok := set[p]; ok {
			g.bodies[p] = upload("chess_piece_"+string(p), pp.Body)
			g.bases[p] = upload("chess_piece_base_"+string(p), pp.Base)
		} else {
			g.bodies[p] = upload("chess_piece_"+string(p), PieceMesh(p))
		}
	}
}

// loadSounds loads the synthesized WAVs. ponytail: Kaiju hands out an Audio
// even when the device failed to open, so a machine without sound just plays nothing.
func (g *Game) loadSounds() {
	g.sounds = map[Sound]*audio.AudioClip{}
	if g.audio = g.host.Audio(); g.audio == nil {
		return
	}
	for s, name := range soundFile {
		if name == "" {
			continue
		}
		if clip, err := g.audio.LoadSound(g.host.AssetDatabase(), name); err == nil {
			g.sounds[Sound(s)] = clip
		} else {
			slog.Warn("sound not loaded", "file", name, "err", err)
		}
	}
}

func (g *Game) play(s Sound) {
	if clip := g.sounds[s]; clip != nil {
		g.audio.Play(clip)
	}
}

func (g *Game) update(float64) {
	for {
		select {
		case m := <-g.net.Inbox:
			g.receive(m)
			continue
		case h := <-g.lanFound:
			if !slices.Contains(g.lanHosts, h) {
				g.lanHosts = append(g.lanHosts, h)
			}
			continue
		default:
		}
		break
	}
	g.input()
	g.animate()
	g.hud()
}

// inGame is true from "start" until the game ends.
func (g *Game) inGame() bool { return g.color != "" && !g.over }

// reset forgets the current game, e.g. when the server no longer has it.
func (g *Game) reset(notice string) {
	g.endAnim()
	g.color, g.queued, g.state, g.over, g.hint = "", "", Msg{}, false, ""
	g.sel.SetLegal(nil)
	g.notice = notice
	g.render()
}

func (g *Game) receive(m Msg) {
	switch m.T {
	case "welcome":
		g.notice = ""
		g.account, g.rating = m.Name, m.Rating // "" when the server no longer knows our login
		if g.queued != "" && g.color == "" {   // reconnected while waiting in the queue
			g.net.Send(g.queueMsg(g.queued))
		}
		switch {
		case g.watchID != "": // reconnected while spectating
			g.net.Send(Msg{T: "watch", GameID: g.watchID})
		case g.view == "watch": // just connected to a Wi-Fi host to list its games
			g.net.Send(Msg{T: "live"})
		}
	case "account":
		g.account, g.rating, g.view = m.Name, m.Rating, ""
		g.notice = "logged in as " + m.Name
	case "rating":
		if m.Name == g.account {
			g.rating = m.Rating
			g.notice = fmt.Sprintf("rating now %.0f", m.Rating)
		}
	case "history":
		if g.view == "history" {
			g.games, g.notice = m.Games, ""
		}
	case "game":
		if g.view == "history" && len(m.FENs) > 0 {
			name := func(s string) string { return cmp.Or(s, "guest/AI") }
			g.replay, g.view, g.notice = NewReplay(m.FENs, m.Moves), "replay", ""
			g.players = name(m.White) + " vs " + name(m.Black) + ", " + m.Result
			g.render()
		}
	case "live":
		if g.view == "watch" {
			g.live, g.notice = m.Games, ""
		}
	case "watching":
		if g.view == "watch" || g.view == "spectate" {
			g.watchID, g.watching = m.GameID, fmt.Sprintf("%s vs %s, %s", m.White, m.Black, m.TC)
			g.view, g.state, g.over, g.notice, g.hint = "spectate", Msg{}, false, "", ""
			g.stopFind()
		}
	case "session_lost":
		g.reset("the server lost our game (restart?)")
	case "offline":
		g.notice = "connection lost, reconnecting..."
	case "queued":
		g.notice = ""
	case "start":
		g.color, g.notice, g.over, g.state = m.Color, "", false, Msg{}
		g.view, g.replay = "", nil
	case "analysis":
		g.hint, g.notice = m.UCI, HintText(m)
		g.render()
	case "error":
		if m.Msg == "not in a game" {
			g.reset("that game is over")
			return
		}
		g.notice = m.Msg
		if g.color == "" {
			g.queued = "" // a refused queue request: back to the menu, with the error shown
		}
	case "state":
		if g.color == "" && g.watchID == "" {
			return // a spectated game's update that raced with Back
		}
		if m.Err != "" {
			g.notice = m.Err
		}
		prev := g.state
		moved := m.FEN != prev.FEN
		if moved {
			g.hint = ""
			if m.Err == "" {
				g.notice = "" // "draw offered", "press Resign again", ... are stale after a move
			}
		}
		g.state, g.received = m, time.Now()
		if ev := MoveEvent(prev, m); ev != SoundNone {
			g.play(ev)
		}
		if moved && prev.FEN != "" && len(m.Last) >= 4 {
			g.startAnim(prev, m.Last)
		}
		if m.Status != "playing" {
			g.queued, g.over, g.notice = "", true, ""
		}
		switch {
		case !g.myTurn():
			g.sel.SetLegal(nil)
		case moved || prev.Status != m.Status:
			g.sel.SetLegal(m.Legal) // a same-position update (a draw offer) keeps the selection and picker
		}
		g.render()
	}
}

func (g *Game) myTurn() bool {
	return g.inGame() && g.state.Status == "playing" && g.color == [2]string{"white", "black"}[g.state.Turn&1]
}

func (g *Game) input() {
	for drained := false; !drained; {
		select {
		case k := <-g.keys:
			g.key(k)
		default:
			drained = true
		}
	}
	clicked := false
	for drained := false; !drained; {
		select {
		case a := <-g.actions:
			g.action(a)
			clicked = true
		default:
			drained = true
		}
	}
	mouse := &g.host.Window.Mouse
	g.cameraInput(mouse)
	// Act on release: a click shorter than a frame overwrites Press with
	// Release before update sees it, but Release always lasts a frame.
	// A click on the HUD (its handler ran in this frame's UI update) is not a board click.
	if !mouse.Released(hid.MouseButtonLeft) || clicked || !g.myTurn() || len(g.ui.Hovered()) > 0 {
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

// cameraInput turns the camera while the right button is dragged ("grab
// the board") and zooms with the wheel.
func (g *Game) cameraInput(mouse *hid.Mouse) {
	p := mouse.Position()
	if mouse.Held(hid.MouseButtonRight) {
		if g.dragging {
			g.orbit.Drag(g.dragFrom.X()-p.X(), g.dragFrom.Y()-p.Y())
			g.aimCamera()
		}
		g.dragFrom, g.dragging = p, true
	} else {
		g.dragging = false
	}
	if mouse.Scrolled() {
		g.orbit.Zoom(mouse.Scroll().Y())
		g.aimCamera()
	}
}

func (g *Game) aimCamera() {
	x, y, z := g.orbit.Eye()
	t := OrbitTarget
	g.host.Cameras.Primary.Camera.SetPositionAndLookAt(matrix.NewVec3(x, y, z), matrix.NewVec3(t[0], t[1], t[2]))
}

// key maps a key press onto the HUD action it mirrors.
func (g *Game) key(k int) {
	screen := g.screen()
	if screen == ScreenLogin { // keys are typing; only Enter and Esc mean something
		switch k {
		case hid.KeyboardKeyReturn, hid.KeyboardKeyEnter:
			g.action("do_login")
		case hid.KeyboardKeyEscape:
			g.action("back")
		}
		return
	}
	if k == hid.KeyboardKeyC { // back to the starting view
		g.orbit = NewOrbit()
		g.aimCamera()
		return
	}
	switch screen {
	case ScreenReplay:
		if a, ok := map[int]string{hid.KeyboardKeyLeft: "prev", hid.KeyboardKeyRight: "next", hid.KeyboardKeyEscape: "back"}[k]; ok {
			g.action(a)
		}
		return
	case ScreenHistory, ScreenWatch, ScreenSpectate:
		if k == hid.KeyboardKeyEscape {
			g.action("back")
		}
		return
	}
	if g.sel.Promoting() {
		if p, ok := map[int]string{hid.KeyboardKeyQ: "promo_q", hid.KeyboardKeyR: "promo_r", hid.KeyboardKeyB: "promo_b", hid.KeyboardKeyN: "promo_n"}[k]; ok {
			g.action(p)
			return
		}
	}
	if i := k - hid.KeyboardKey1; i >= 0 && i < len(g.menu.Presets) {
		g.action("tc:" + g.menu.Presets[i])
		return
	}
	if a, ok := map[int]string{hid.KeyboardKeyA: "ai", hid.KeyboardKeyP: "pvp", hid.KeyboardKeyR: "resign", hid.KeyboardKeyW: "watch_view",
		hid.KeyboardKeyD: "draw", hid.KeyboardKeyH: "hint", hid.KeyboardKeyN: "newgame"}[k]; ok {
		g.action(a)
	}
}

func (g *Game) screen() Screen { return ScreenOf(g.view, g.color, g.queued, g.over) }

// field is the text in the HUD input with id.
func (g *Game) field(id string) string {
	if e, ok := g.doc.GetElementById(id); ok {
		return e.UI.ToInput().Text()
	}
	return ""
}

// action runs a HUD button (or its key). Actions that don't fit the screen are ignored.
func (g *Game) action(a string) {
	screen := g.screen()
	a, arg, _ := strings.Cut(a, ":")
	switch a {
	case "level":
		if screen == ScreenMenu {
			n, _ := strconv.Atoi(arg)
			g.menu.SetLevel(n)
		}
	case "rated":
		if screen == ScreenMenu && g.account != "" {
			g.menu.Rated = !g.menu.Rated
		}
	case "login_view":
		if screen == ScreenMenu {
			g.view, g.notice = "login", ""
		}
	case "do_login", "do_register":
		if screen == ScreenLogin {
			g.net.Send(Msg{T: strings.TrimPrefix(a, "do_"), Name: strings.TrimSpace(g.field("name")), Password: g.field("password")})
			g.notice = "checking..."
		}
	case "history":
		if screen == ScreenMenu && g.account != "" {
			g.view, g.games, g.notice = "history", nil, "loading..."
			g.net.Send(Msg{T: "history"})
		}
	case "game":
		if screen == ScreenHistory {
			g.notice = "loading..."
			g.net.Send(Msg{T: "game", GameID: arg})
		}
	case "prev", "next":
		if screen == ScreenReplay {
			g.replay.Step(map[string]int{"prev": -1, "next": 1}[a])
			g.render()
		}
	case "back":
		if screen == ScreenSpectate {
			g.stopWatching()
			return
		}
		if screen == ScreenLogin || screen == ScreenHistory || screen == ScreenReplay || screen == ScreenJoin || screen == ScreenWatch {
			g.stopFind()
			g.view, g.replay, g.notice = BackView(g.view), nil, "" // g.games is kept for the history list
			g.render()
		}
	case "watch_view":
		if screen == ScreenMenu {
			g.view, g.live, g.notice = "watch", nil, "loading..."
			g.net.Send(Msg{T: "live"})
			g.findLANHosts() // other computers' games are on their own servers
		}
	case "refresh":
		if screen == ScreenWatch {
			g.net.Send(Msg{T: "live"})
		}
	case "watch":
		if screen == ScreenWatch {
			g.notice = "loading..."
			g.net.Send(Msg{T: "watch", GameID: arg})
		}
	case "watch_host":
		if screen == ScreenWatch {
			if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(g.lanHosts) {
				h := g.lanHosts[i]
				g.live, g.notice = nil, "connecting to "+h.Name+"..."
				g.connect(h.Addr) // its welcome asks for the list (see receive)
			}
		}
	case "ai", "pvp":
		if screen == ScreenMenu || screen == ScreenOver {
			g.queue(a)
		}
	case "host":
		if screen != ScreenMenu {
			return
		}
		restarted := !g.hosting
		if err := g.hostLAN(); err != nil {
			g.notice = err.Error()
			return
		}
		name, _ := os.Hostname()
		g.lan = fmt.Sprintf("Hosting as %s (%s), time control %s. On your friend's computer: Join Wi-Fi game. If Windows asks, allow access on private networks.",
			name, strings.Join(LANAddrs(), ", "), g.menu.TC())
		g.menu.Rated = false
		if !restarted && g.net.addr == localAddr {
			g.queue("pvp") // already open to the Wi-Fi: just wait again
		} else {
			if g.net.addr != localAddr {
				g.connect(localAddr) // we had joined someone else
			}
			g.reset("")
			g.queued = "pvp" // sent by the welcome on the new connection
		}
	case "join_view":
		if screen == ScreenMenu {
			g.view, g.notice = "join", ""
			g.findLANHosts()
		}
	case "join":
		if screen == ScreenJoin {
			if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(g.lanHosts) {
				h := g.lanHosts[i]
				g.joinLAN(h.Addr, h.Name, h.TC)
			}
		}
	case "join_addr":
		if screen == ScreenJoin {
			if a := strings.TrimSpace(g.field("addr")); a != "" {
				g.joinLAN(JoinAddr(a), "", "")
			}
		}
	case "newgame":
		if screen == ScreenOver && g.watchID != "" {
			g.stopWatching()
		} else if screen == ScreenOver {
			g.reset("")
		}
	case "resign":
		if !g.inGame() {
			return
		}
		if time.Since(g.resignAt) < 3*time.Second { // second press confirms
			g.net.Send(Msg{T: "resign"})
			g.resignAt = time.Time{}
		} else {
			g.resignAt = time.Now()
			g.notice = "press Resign again within 3 s to resign"
		}
	case "hint":
		if g.inGame() && g.state.Status == "playing" {
			g.notice = "thinking..."
			g.net.Send(Msg{T: "analyze", MS: 1500, MultiPV: 3})
		}
	case "draw":
		if !g.inGame() {
			return
		}
		if g.state.DrawOffer != "" && g.state.DrawOffer != g.color {
			g.net.Send(Msg{T: "draw_accept"})
		} else {
			g.net.Send(Msg{T: "draw_offer"})
			g.notice = "draw offered"
		}
	case "promo_q", "promo_r", "promo_b", "promo_n":
		if mv, ok := g.sel.Promote(a[len(a)-1]); ok {
			g.net.Send(Msg{T: "move", UCI: mv})
		}
		g.render()
	case "tc":
		if screen == ScreenMenu {
			g.menu.Select(slices.Index(g.menu.Presets, arg))
		}
	}
}

// stopWatching leaves the spectated game for the live-games list.
func (g *Game) stopWatching() {
	g.net.Send(Msg{T: "unwatch"})
	g.watchID, g.watching = "", ""
	g.reset("")
	g.view, g.live, g.notice = "watch", nil, "loading..."
	g.net.Send(Msg{T: "live"})
}

func (g *Game) queue(mode string) {
	g.watchID, g.watching, g.view = "", "", "" // the server stops our spectating too
	g.reset("")
	g.queued = mode
	g.net.Send(g.queueMsg(mode))
}

// queueMsg asks for a game in mode with the menu's choices.
func (g *Game) queueMsg(mode string) Msg {
	m := Msg{T: "queue", Mode: mode, TC: g.menu.TC()}
	if mode == "ai" {
		m.Level = g.menu.Level
	} else {
		m.Rated = g.menu.Rated && g.account != ""
	}
	return m
}

func (g *Game) flipped() bool { return g.color == "black" }

// hud rebuilds the HUD document when what it shows changes, and keeps the
// clock labels ticking in place (a rebuild per second could eat a click).
func (g *Game) hud() {
	d := g.hudData()
	if key := d.Key(); key != g.hudKey {
		g.hudKey = key
		if g.doc != nil {
			g.doc.Destroy()
		}
		funcs := map[string]func(*document.Element){} // a fresh map: Destroy clears it
		for _, a := range hudActions {
			funcs[a] = func(e *document.Element) {
				act := a
				if attr := map[string]string{"tc": "data-tc", "level": "data-level", "game": "data-id", "join": "data-id", "watch": "data-id", "watch_host": "data-id"}[a]; attr != "" {
					act += ":" + e.Attribute(attr)
				}
				select {
				case g.actions <- act:
				default:
				}
			}
		}
		g.doc = markup.DocumentFromHTMLString(&g.ui, hudHTML, "", d, funcs, nil)
		g.clocks = [2]string{}
	}
	if d.Screen == ScreenLogin {
		if e, ok := g.doc.GetElementById("notice"); ok {
			if l := e.InnerLabel(); l != nil && l.Text() != d.Notice {
				l.SetText(d.Notice)
			}
		}
	}
	w, b := Clocks(g.state, time.Since(g.received))
	for i, ms := range []int64{w, b} {
		if t := ClockText(ms); t != g.clocks[i] {
			if e, ok := g.doc.GetElementById([2]string{"wclock", "bclock"}[i]); ok {
				if l := e.InnerLabel(); l != nil {
					l.SetText(t)
					g.clocks[i] = t
				}
			}
		}
	}
	mine := w
	if g.color == "black" {
		mine = b
	}
	// ponytail: an increment can lift the clock back over 10 s, so the warning may sound again.
	if g.inGame() && g.state.Status == "playing" && LowTime(g.mine, mine) {
		g.play(SoundLowTime)
	}
	g.mine = mine
}

func (g *Game) hudData() HUDData {
	s := g.state
	d := HUDData{
		Screen: g.screen(), Presets: g.menu.Views(), TC: g.menu.TC(), Levels: g.menu.LevelViews(), Rated: g.menu.Rated,
		You: g.color, WhiteToMove: s.Turn == 0, Last: s.Last, Notice: g.notice,
		DrawOffered: g.inGame() && s.DrawOffer != "" && s.DrawOffer != g.color,
		Promo:       g.sel.Promoting(),
		LAN:         g.lan,
		Watching:    g.watching,
	}
	for _, gi := range g.live {
		d.Live = append(d.Live, GameRow{ID: gi.ID, Text: LiveRowText(gi)})
	}
	for i, h := range g.lanHosts {
		d.Hosts = append(d.Hosts, GameRow{ID: fmt.Sprint(i), Text: fmt.Sprintf("%s (%s, %s)", h.Name, h.Addr, h.TC)})
	}
	switch {
	case g.myTurn():
		d.Turn = "your move"
	case s.Turn == 1:
		d.Turn = "black to move"
	default:
		d.Turn = "white to move"
	}
	if s.DelayMs > 0 {
		d.Delay = fmt.Sprintf("%d s delay", s.DelayMs/1000)
	}
	if g.over {
		d.Head, d.Reason = GameOverText(s.Status, s.Result)
		d.Turn = "game over"
	}
	if g.account != "" {
		d.Account = fmt.Sprintf("%s (%.0f)", g.account, g.rating)
	}
	for _, gi := range g.games {
		d.Games = append(d.Games, GameRow{ID: gi.ID, Text: GameRowText(gi)})
	}
	if d.Screen == ScreenReplay {
		d.Head, d.Reason, d.Last = g.players, g.replay.Label(), g.replay.Last()
	}
	return d
}

// startAnim slides the piece that made move from its old square, and fades
// out what it captured on board prev. ponytail: in castling only the king
// slides and the rook jumps; animate both if it looks wrong to anyone.
func (g *Game) startAnim(prev Msg, move string) {
	g.endAnim() // a reply can arrive mid-slide
	g.anim = &anim{to: squareOf(move[2:4]), start: time.Now()}
	g.anim.fromX, g.anim.fromZ = SquareCenter(squareOf(move[:2]), g.flipped())
	pb, err := ParsePlacement(prev.FEN)
	if err != nil {
		return
	}
	if sq, ch, ok := Captured(pb, move); ok {
		v := g.ghosts[ch]
		if v == nil {
			v = g.newVisual(g.matFade, ch)
			g.ghosts[ch] = v
		}
		g.anim.ghost, g.anim.ghostColor = v, v.sd.Color
		x, z := SquareCenter(sq, g.flipped())
		v.e.Transform.SetPosition(matrix.NewVec3(x, 0, z))
		v.e.Transform.SetScale(matrix.Vec3One())
	}
}

// animate advances the running move animation, if any. render has already
// put every piece on its final square; this pulls the mover back along its path.
func (g *Game) animate() {
	a := g.anim
	if a == nil {
		return
	}
	t := float32(time.Since(a.start)) / float32(animDuration)
	if v := g.at[a.to]; v != nil {
		x, z := SquareCenter(a.to, g.flipped())
		e := Ease(t)
		v.e.Transform.SetPosition(matrix.NewVec3(a.fromX+(x-a.fromX)*e, 0, a.fromZ+(z-a.fromZ)*e))
	}
	if a.ghost != nil {
		c, f := a.ghostColor, feltColor
		c.SetA(max(1-t, 0))
		f.SetA(max(1-t, 0))
		a.ghost.sd.Color = c
		if a.ghost.base != nil {
			a.ghost.base.Color = f
		}
	}
	if t >= 1 {
		g.endAnim()
	}
}

// endAnim drops the running animation, hiding its captured piece.
func (g *Game) endAnim() {
	if a := g.anim; a != nil && a.ghost != nil {
		a.ghost.e.Transform.SetScale(matrix.Vec3Zero())
		a.ghost.sd.Color = a.ghostColor
		if a.ghost.base != nil {
			a.ghost.base.Color = feltColor
		}
	}
	g.anim = nil
}

// render repaints squares and repositions pieces from the latest state.
func (g *Game) render() {
	flip := g.flipped()
	targets := map[int]bool{}
	for _, t := range g.sel.Targets() {
		targets[t] = true
	}
	hint := map[int]bool{}
	if len(g.hint) >= 4 {
		hint[squareOf(g.hint[:2])] = true
		hint[squareOf(g.hint[2:4])] = true
	}
	fen, lastMove := g.state.FEN, g.state.Last
	if g.replay != nil && !g.inGame() {
		fen, lastMove = g.replay.FEN(), g.replay.Last()
	}
	last := map[int]bool{}
	if l := lastMove; len(l) >= 4 {
		last[squareOf(l[:2])] = true
		last[squareOf(l[2:4])] = true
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
		case hint[board]:
			c = hintColor
		case last[board]:
			c = lastColor
		}
		g.squares[sq].Color = c
	}

	if fen == "" {
		fen = startFEN // the menu shows a set-up board
	}
	board, err := ParsePlacement(fen)
	if err != nil {
		board = [64]byte{}
	}
	g.at = [64]*visual{}
	used := map[byte]int{}
	for sq, ch := range board {
		if ch == 0 {
			continue
		}
		vs := g.pool[ch]
		if used[ch] == len(vs) {
			vs = append(vs, g.newVisual(g.mat, ch))
			g.pool[ch] = vs
		}
		v := vs[used[ch]]
		used[ch]++
		g.at[sq] = v
		x, z := SquareCenter(sq, flip)
		v.e.Transform.SetPosition(matrix.NewVec3(x, 0, z))
		v.e.Transform.SetScale(matrix.Vec3One())
	}
	for ch, vs := range g.pool { // hide pieces no longer on the board
		for _, v := range vs[used[ch]:] {
			v.e.Transform.SetScale(matrix.Vec3Zero())
		}
	}
	g.animate() // keep a running slide in place instead of snapping for a frame
}

func (g *Game) newVisual(mat *rendering.Material, ch byte) *visual {
	lower := ch | 0x20
	col := whitePiece
	if ch == lower {
		col = blackPiece
	}
	v := &visual{}
	v.e = g.newEntity(mat, g.bodies[lower], g.tex, &v.sd)
	v.sd.Color = col
	if base := g.bases[lower]; base != nil {
		g.newEntity(mat, base, g.tex, &v.base).SetParent(v.e) // moves, hides and scales with the body
		v.base.Color = feltColor
	}
	if lower == 'n' && ch != lower {
		v.e.Transform.SetRotation(matrix.NewVec3(0, 180, 0)) // white knights face right, black left
	}
	return v
}

// localAddr is where the built-in server listens for this client.
const localAddr = "127.0.0.1:7777"

// runServer starts the game server inside the client on addr, so a player
// only double-clicks the exe. It is on loopback (no firewall prompt) until
// the player hosts a Wi-Fi game. stop shuts it down gracefully.
func runServer(addr string) (stop func(), err error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Warn("built-in server not started", "addr", addr, "err", err)
		return nil, err
	}
	dir := "."
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	data := filepath.Join(dir, "data") // accounts, ratings, crash log: beside the game
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := server.Run(ctx, server.Options{
			Listener: ln, AIDepth: 6,
			DataDir: data, DB: filepath.Join(data, "chess.db"),
		})
		if err != nil {
			slog.Warn("built-in server stopped", "err", err)
		}
	}()
	return func() {
		cancel()
		select { // let it close the crash log and database
		case <-done:
		case <-time.After(5 * time.Second):
		}
	}, nil
}

// hostLAN reopens the built-in server to the network and answers joiners.
// The client drops its connection, reconnects, and its welcome re-sends the
// queue request (see receive), so it waits for the friend without a duplicate.
func (g *Game) hostLAN() error {
	if !g.hosting {
		if g.stopSrv == nil {
			return fmt.Errorf("hosting needs the built-in server (unset KAIJU_CHESS_ADDR)")
		}
		g.stopSrv()
		stop, err := runServer(":7777")
		if err != nil {
			g.stopSrv, _ = runServer(localAddr) // back to local play
			return fmt.Errorf("could not open port 7777 to the network: %w", err)
		}
		g.stopSrv, g.hosting = stop, true
		ctx, cancel := context.WithCancel(context.Background())
		g.lanStop = cancel
		name, _ := os.Hostname()
		tc := g.menu.TC() // fixed while hosting: the joiner copies it
		go func() {
			if err := AnswerLAN(ctx, name, 7777, func() string { return tc }); err != nil {
				slog.Warn("not answering Wi-Fi joiners", "err", err)
			}
		}()
	}
	return nil
}

// findLANHosts starts listing Wi-Fi games for the join screen.
func (g *Game) findLANHosts() {
	g.stopFind()
	g.lanHosts = nil
	ctx, cancel := context.WithCancel(context.Background())
	g.findStop = cancel
	go func() {
		err := FindLAN(ctx, func(h LANHost) {
			select {
			case g.lanFound <- h:
			default:
			}
		})
		if err != nil {
			slog.Warn("looking for Wi-Fi games", "err", err)
		}
	}()
}

func (g *Game) stopFind() {
	if g.findStop != nil {
		g.findStop()
		g.findStop = nil
	}
}

func (g *Game) stopLAN() {
	g.stopFind()
	if g.lanStop != nil {
		g.lanStop()
	}
}

// connect switches the client to the server at addr. Only our own server
// gets the token file: it is that server's session.
func (g *Game) connect(addr string) {
	g.net.Stop()
	g.net = NewClient(addr)
	if addr == localAddr {
		g.net.TokenFile = g.tokenFile
	}
	go g.net.Run()
}

// joinLAN switches the connection to a host's server and waits there for
// the host's game. tc is the host's time control ("" = keep ours).
func (g *Game) joinLAN(addr, name, tc string) {
	g.stopFind()
	if tc != "" {
		if i := slices.Index(g.menu.Presets, tc); i >= 0 {
			g.menu.Sel = i
		} else {
			g.menu.Presets, g.menu.Sel = append(g.menu.Presets, tc), len(g.menu.Presets)
		}
	}
	g.connect(addr)
	g.view, g.menu.Rated = "", false
	g.reset("")
	g.queued = "pvp" // sent by the welcome from the host's server
	if name == "" {
		name = addr
	}
	g.lan = "Joined " + name + ", starting the game..."
}

func getGame() bootstrap.GameInterface { return &Game{} }

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
