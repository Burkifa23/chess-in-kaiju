package main

// The in-game HUD as Kaiju UI markup (a Go html/template, parsed by Kaiju's
// markup package). Pure, so the template is checked by tests; chess_game.go
// rebuilds the document when HUDData changes and sets the clocks in place.

import "fmt"

// HUDData is everything the HUD shows except the running clocks, which tick
// every second and are written straight into the #wclock/#bclock labels.
type HUDData struct {
	Screen      Screen
	Presets     []Preset
	TC          string
	You         string // "white" or "black"
	Turn        string // "your move", "white to move", ...
	WhiteToMove bool
	Delay       string // "3 s delay", or ""
	Last        string
	Notice      string
	DrawOffered bool   // the opponent offers a draw
	Promo       bool   // the promotion picker is open
	Head        string // game over: result; replay: the players
	Reason      string // game over: why; replay: "move n of m"
	Levels      []Preset
	Account     string // "alice (1500)" when logged in, "" for a guest
	Rated       bool   // the rated toggle is on
	Games       []GameRow
	LAN         string    // waiting screen: hosting or joining on Wi-Fi
	Hosts       []GameRow // join and watch screens: Wi-Fi games found
	Live        []GameRow // watch screen: games in progress on this server
	Watching    string    // "alice vs bob, 5+3" while spectating
}

type Preset struct {
	Label string
	Sel   bool
	ID    string // AI levels: the level number
}

// GameRow is one history entry.
type GameRow struct{ ID, Text string }

// LiveRowText describes a game in progress.
func LiveRowText(g GameInfo) string {
	s := fmt.Sprintf("%s vs %s, %s", g.White, g.Black, g.TC)
	if g.Rated {
		s += " rated"
	}
	return s
}

// GameRowText describes a history entry.
func GameRowText(g GameInfo) string {
	name := func(s string) string {
		if s == "" {
			return "guest/AI"
		}
		return s
	}
	s := fmt.Sprintf("%s vs %s, %s %s, %s", name(g.White), name(g.Black), g.Result, g.Termination, g.TC)
	if g.Rated {
		s += " rated"
	}
	return s
}

// LevelViews are the AI levels as the HUD shows them.
func (m *Menu) LevelViews() []Preset {
	out := make([]Preset, 5)
	for i := range out {
		out[i] = Preset{Label: LevelName(i + 1), Sel: i+1 == m.Level, ID: fmt.Sprint(i + 1)}
	}
	return out
}

// Key identifies the document d builds, so the HUD is rebuilt only when it
// changes. On the login screen it is constant: a rebuild would wipe the
// inputs, so the notice there is updated in place (#notice).
func (d HUDData) Key() string {
	if d.Screen == ScreenLogin {
		return "login"
	}
	return fmt.Sprintf("%+v", d)
}

// Screen tests for the template.
func (d HUDData) Menu() bool    { return d.Screen == ScreenMenu }
func (d HUDData) Waiting() bool { return d.Screen == ScreenWaiting }
func (d HUDData) Game() bool {
	return d.Screen == ScreenGame || d.Screen == ScreenOver || d.Screen == ScreenSpectate
}
func (d HUDData) Over() bool    { return d.Screen == ScreenOver }
func (d HUDData) Login() bool   { return d.Screen == ScreenLogin }
func (d HUDData) History() bool { return d.Screen == ScreenHistory }
func (d HUDData) Replay() bool  { return d.Screen == ScreenReplay }
func (d HUDData) Join() bool    { return d.Screen == ScreenJoin }
func (d HUDData) Watch() bool   { return d.Screen == ScreenWatch }

// hudActions are the onclick handler names; each mirrors a key (see Game.key).
// "tc", "level" and "game" read their argument from the button's data-tc,
// data-level and data-id.
var hudActions = []string{"tc", "ai", "pvp", "resign", "draw", "hint", "newgame", "promo_q", "promo_r", "promo_b", "promo_n",
	"level", "rated", "login_view", "history", "back", "do_login", "do_register", "game", "prev", "next",
	"host", "join_view", "join", "join_addr", "watch_view", "watch", "watch_host", "refresh"}

const hudHTML = `<!DOCTYPE html>
<html>
<head>
<style>
body { z-index: 10; font-size: 16px; }
.panel { position: absolute; color: #f2ead8; background-color: #1b1612; border: 2px solid #6b5640; border-radius: 6px; padding: 10px; }
.side { left: 12px; top: 12px; width: 250px; }
.center { left: 50%; top: 50%; width: 440px; transform: translate(-50% -50%); text-align: center; }
.row { width: 100%; height: 28px; }
.line { width: 100%; height: 22px; }
.note { width: 100%; }
.name { position: absolute; left: 10px; }
.clock { position: absolute; right: 10px; font-size: 22px; }
.active { color: #ffd34d; }
.dim { color: #b8a98f; }
.title { font-size: 28px; margin-bottom: 8px; }
.head { font-size: 26px; margin-bottom: 4px; }
.btns { width: 100%; margin-top: 8px; }
button { margin: 3px; padding: 4px 8px; color: #f2ead8; background-color: #4a3a2a; border: 1px solid #8d7254; border-radius: 4px; }
button.sel { background-color: #a8742e; }
input { width: 400px; height: 30px; }
</style>
</head>
<body>
{{if .Menu}}
<div class="panel center">
	<div class="title">Chess in Kaiju</div>
	<div class="line dim">Time control (minutes+increment, d = delay), keys 1-{{len .Presets}}</div>
	<div class="btns">{{range .Presets}}<button {{if .Sel}}class="sel" {{end}}onclick="tc" data-tc="{{.Label}}">{{.Label}}</button>{{end}}</div>
	<div class="line dim">AI level</div>
	<div class="btns">{{range .Levels}}<button {{if .Sel}}class="sel" {{end}}onclick="level" data-level="{{.ID}}">{{.Label}}</button>{{end}}</div>
	<div class="btns"><button onclick="ai">Play AI (A)</button><button onclick="pvp">Find opponent (P)</button></div>
	<div class="line dim">Play a friend on the same Wi-Fi</div>
	<div class="btns"><button onclick="host">Host Wi-Fi game</button><button onclick="join_view">Join Wi-Fi game</button></div>
	<div class="btns"><button onclick="watch_view">Watch live games (W)</button></div>
	{{if .Account}}
	<div class="line">{{.Account}}</div>
	<div class="btns"><button {{if .Rated}}class="sel" {{end}}onclick="rated">Rated</button><button onclick="history">History</button></div>
	{{else}}
	<div class="btns"><button onclick="login_view">Log in / Register</button></div>
	{{end}}
	{{if .Notice}}<div class="line dim">{{.Notice}}</div>{{end}}
</div>
{{end}}
{{if .Login}}
<div class="panel center">
	<div class="head">Log in</div>
	<input type="text" id="name" placeholder="name" />
	<input type="password" id="password" placeholder="password" />
	<div class="btns"><button onclick="do_login">Log in</button><button onclick="do_register">Register</button><button onclick="back">Back</button></div>
	<div id="notice" class="line dim">{{.Notice}}</div>
</div>
{{end}}
{{if .History}}
<div class="panel center">
	<div class="head">Your games</div>
	{{range .Games}}<div class="line"><button onclick="game" data-id="{{.ID}}">{{.Text}}</button></div>{{else}}<div class="line dim">no finished games yet</div>{{end}}
	<div class="btns"><button onclick="back">Back</button></div>
	{{if .Notice}}<div class="line dim">{{.Notice}}</div>{{end}}
</div>
{{end}}
{{if .Join}}
<div class="panel center">
	<div class="head">Join a Wi-Fi game</div>
	{{range .Hosts}}<div class="line"><button onclick="join" data-id="{{.ID}}">{{.Text}}</button></div>{{else}}<div class="line dim">looking for games on this network...</div>{{end}}
	<div class="line dim">Not listed? Type the address the host's screen shows:</div>
	<input type="text" id="addr" placeholder="192.168.1.23" />
	<div class="btns"><button onclick="join_addr">Join address</button><button onclick="back">Back</button></div>
</div>
{{end}}
{{if .Watch}}
<div class="panel center">
	<div class="head">Live games</div>
	{{range .Live}}<div class="line"><button onclick="watch" data-id="{{.ID}}">{{.Text}}</button></div>{{else}}<div class="line dim">no games in progress on this server</div>{{end}}
	{{if .Hosts}}<div class="line dim">Wi-Fi games: list the games on that computer</div>{{end}}
	{{range .Hosts}}<div class="line"><button onclick="watch_host" data-id="{{.ID}}">{{.Text}}</button></div>{{end}}
	<div class="btns"><button onclick="refresh">Refresh</button><button onclick="back">Back</button></div>
	{{if .Notice}}<div class="line dim">{{.Notice}}</div>{{end}}
</div>
{{end}}
{{if .Replay}}
<div class="panel side">
	<div class="line">{{.Head}}</div>
	<div class="line dim">{{.Reason}}{{if .Last}}, {{.Last}}{{end}}</div>
	<div class="btns"><button onclick="prev">Prev (Left)</button><button onclick="next">Next (Right)</button><button onclick="back">Back</button></div>
</div>
{{end}}
{{if .Waiting}}
<div class="panel center">
	<div class="head">Waiting for an opponent</div>
	<div class="line dim">{{.TC}} {{.Notice}}</div>
	{{if .LAN}}<div class="note">{{.LAN}}</div>{{end}}
</div>
{{end}}
{{if .Game}}
<div class="panel side">
	<div class="line dim">{{if .You}}You play {{.You}}{{end}}{{if .Watching}}Watching {{.Watching}}{{end}}{{if .Delay}}, {{.Delay}}{{end}}</div>
	<div class="row{{if .WhiteToMove}} active{{end}}"><div class="name">White</div><div id="wclock" class="clock">0:00</div></div>
	<div class="row{{if not .WhiteToMove}} active{{end}}"><div class="name">Black</div><div id="bclock" class="clock">0:00</div></div>
	<div class="line">{{.Turn}}</div>
	{{if .Last}}<div class="line dim">last move {{.Last}}</div>{{end}}
	{{if .DrawOffered}}<div class="line active">draw offered: press Draw to accept</div>{{end}}
	{{if .Notice}}<div class="note dim">{{.Notice}}</div>{{end}}
	{{if .Watching}}{{if not .Over}}<div class="btns"><button onclick="back">Stop watching (Esc)</button></div>{{end}}
	{{else if not .Over}}<div class="btns"><button onclick="resign">Resign (R)</button><button onclick="draw">Draw (D)</button><button onclick="hint">Hint (H)</button></div>{{end}}
</div>
{{end}}
{{if .Promo}}
<div class="panel center">
	<div class="head">Promote to</div>
	<div class="btns"><button onclick="promo_q">Queen (Q)</button><button onclick="promo_r">Rook (R)</button><button onclick="promo_b">Bishop (B)</button><button onclick="promo_n">Knight (N)</button></div>
</div>
{{end}}
{{if .Over}}
<div class="panel center">
	<div class="head">{{.Head}}</div>
	<div class="line dim">{{.Reason}}</div>
	<div class="btns"><button onclick="newgame">{{if .Watching}}Back to live games (N){{else}}New game (N){{end}}</button></div>
</div>
{{end}}
</body>
</html>`
