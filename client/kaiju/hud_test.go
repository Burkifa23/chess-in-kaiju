package main

import (
	"html"
	"html/template"
	"regexp"
	"strings"
	"testing"
)

func renderHUD(t *testing.T, d HUDData) string {
	t.Helper()
	var sb strings.Builder
	if err := template.Must(template.New("html").Parse(hudHTML)).Execute(&sb, d); err != nil {
		t.Fatal(err)
	}
	return html.UnescapeString(sb.String()) // as Kaiju's HTML parser decodes it
}

func TestHUDScreens(t *testing.T) {
	m := NewMenu("5+3")
	menu := renderHUD(t, HUDData{Screen: ScreenMenu, Presets: m.Views()})
	for _, want := range []string{`onclick="ai"`, `onclick="pvp"`, `data-tc="5+0d3"`, `class="sel" onclick="tc" data-tc="5+3"`} {
		if !strings.Contains(menu, want) {
			t.Errorf("menu lacks %s", want)
		}
	}
	game := renderHUD(t, HUDData{Screen: ScreenGame, You: "white", Delay: "3 s delay", Last: "e2e4", DrawOffered: true})
	for _, want := range []string{`id="wclock"`, `id="bclock"`, "3 s delay", "e2e4", "draw offered", `onclick="resign"`, `onclick="draw"`, `onclick="hint"`} {
		if !strings.Contains(game, want) {
			t.Errorf("game HUD lacks %s", want)
		}
	}
	if strings.Contains(game, `onclick="ai"`) || strings.Contains(game, "Promote") {
		t.Error("game HUD shows the menu or the picker")
	}
	promo := renderHUD(t, HUDData{Screen: ScreenGame, Promo: true})
	for _, p := range "qrbn" {
		if !strings.Contains(promo, `onclick="promo_`+string(p)+`"`) {
			t.Errorf("picker lacks %c", p)
		}
	}
	over := renderHUD(t, HUDData{Screen: ScreenOver, Head: "White wins", Reason: "checkmate"})
	if !strings.Contains(over, "White wins") || !strings.Contains(over, `onclick="newgame"`) || strings.Contains(over, `onclick="resign"`) {
		t.Error("game-over panel wrong")
	}
	// Every handler in the markup must be one the game registers.
	for _, doc := range []string{menu, game, promo, over} {
		for _, m := range regexp.MustCompile(`onclick="([^"]*)"`).FindAllStringSubmatch(doc, -1) {
			if !strings.Contains(" "+strings.Join(hudActions, " ")+" ", " "+m[1]+" ") {
				t.Errorf("unregistered handler %q", m[1])
			}
		}
	}
}

func TestHUDOnlineScreens(t *testing.T) {
	m := NewMenu("5+3")
	guest := renderHUD(t, HUDData{Screen: ScreenMenu, Presets: m.Views(), Levels: m.LevelViews()})
	for _, want := range []string{`onclick="level" data-level="1"`, `class="sel" onclick="level" data-level="3"`, "Beginner", `onclick="login_view"`} {
		if !strings.Contains(guest, want) {
			t.Errorf("guest menu lacks %s", want)
		}
	}
	if strings.Contains(guest, `onclick="rated"`) || strings.Contains(guest, `onclick="history"`) {
		t.Error("guest sees rated or history")
	}
	user := renderHUD(t, HUDData{Screen: ScreenMenu, Presets: m.Views(), Account: "alice (1500)", Rated: true})
	for _, want := range []string{"alice (1500)", `class="sel" onclick="rated"`, `onclick="history"`} {
		if !strings.Contains(user, want) {
			t.Errorf("signed-in menu lacks %s", want)
		}
	}
	login := renderHUD(t, HUDData{Screen: ScreenLogin, Notice: "wrong password"})
	for _, want := range []string{`id="name"`, `type="password" id="password"`, `onclick="do_login"`, `onclick="do_register"`, `onclick="back"`, "wrong password"} {
		if !strings.Contains(login, want) {
			t.Errorf("login lacks %s", want)
		}
	}
	hist := renderHUD(t, HUDData{Screen: ScreenHistory, Games: []GameRow{{ID: "g7", Text: "alice vs AI 1-0"}}})
	for _, want := range []string{`onclick="game" data-id="g7"`, "alice vs AI 1-0", `onclick="back"`} {
		if !strings.Contains(hist, want) {
			t.Errorf("history lacks %s", want)
		}
	}
	replay := renderHUD(t, HUDData{Screen: ScreenReplay, Head: "alice vs bob", Reason: "move 3 of 40", Last: "g1f3"})
	for _, want := range []string{"alice vs bob", "move 3 of 40", "g1f3", `onclick="prev"`, `onclick="next"`, `onclick="back"`} {
		if !strings.Contains(replay, want) {
			t.Errorf("replay lacks %s", want)
		}
	}
	for _, doc := range []string{guest, user, login, hist, replay} {
		for _, m := range regexp.MustCompile(`onclick="([^"]*)"`).FindAllStringSubmatch(doc, -1) {
			if !strings.Contains(" "+strings.Join(hudActions, " ")+" ", " "+m[1]+" ") {
				t.Errorf("unregistered handler %q", m[1])
			}
		}
	}
}

func TestGameRowText(t *testing.T) {
	if got := GameRowText(GameInfo{White: "alice", Black: "", Result: "1-0", Termination: "checkmate", TC: "5+3", Rated: true}); got != "alice vs guest/AI, 1-0 checkmate, 5+3 rated" {
		t.Fatalf("%q", got)
	}
}

// The login screen's notice is a labelled element, updated in place so a
// message never rebuilds the form and wipes what the user typed.
func TestLoginNoticeIsInPlace(t *testing.T) {
	if login := renderHUD(t, HUDData{Screen: ScreenLogin}); !strings.Contains(login, `id="notice"`) {
		t.Fatal("login has no in-place notice")
	}
	a, b := HUDData{Screen: ScreenLogin, Notice: "x", Account: "a"}, HUDData{Screen: ScreenLogin, Notice: "y"}
	if a.Key() != b.Key() {
		t.Fatal("a notice change rebuilds the login form")
	}
	if (HUDData{Screen: ScreenMenu, Notice: "x"}).Key() == (HUDData{Screen: ScreenMenu, Notice: "y"}).Key() {
		t.Fatal("menu notice changes must rebuild")
	}
}

// A hint with alternatives is longer than one line, so the game panel's
// notice must wrap instead of sitting in a fixed-height line.
func TestGameNoticeWraps(t *testing.T) {
	game := renderHUD(t, HUDData{Screen: ScreenGame, Notice: "hint: e2e4 (+0.25, depth 9), d2d4 (+0.20), g1f3 (+0.15)"})
	if !strings.Contains(game, `<div class="note dim">hint:`) {
		t.Fatal("game notice is in a fixed-height line")
	}
}

func TestHUDSpectating(t *testing.T) {
	list := renderHUD(t, HUDData{Screen: ScreenWatch,
		Live:  []GameRow{{ID: "g1", Text: LiveRowText(GameInfo{White: "alice", Black: "AI", TC: "5+3"})}},
		Hosts: []GameRow{{ID: "0", Text: "den-pc (192.168.1.5:7777, 3+2)"}}})
	for _, want := range []string{`onclick="watch" data-id="g1"`, "alice vs AI, 5+3", `onclick="watch_host" data-id="0"`, `onclick="refresh"`, `onclick="back"`} {
		if !strings.Contains(list, want) {
			t.Errorf("live list lacks %s", want)
		}
	}
	watching := renderHUD(t, HUDData{Screen: ScreenSpectate, Watching: "alice vs bob, 5+3", Last: "e2e4"})
	for _, want := range []string{"Watching alice vs bob, 5+3", `id="wclock"`, "e2e4", `onclick="back"`} {
		if !strings.Contains(watching, want) {
			t.Errorf("spectator view lacks %s", want)
		}
	}
	for _, no := range []string{`onclick="resign"`, `onclick="draw"`, `onclick="hint"`, "You play"} {
		if strings.Contains(watching, no) {
			t.Errorf("a spectator must not get %s", no)
		}
	}
	over := renderHUD(t, HUDData{Screen: ScreenOver, Watching: "alice vs bob, 5+3", Head: "White wins"})
	if !strings.Contains(over, "Back to live games") || strings.Contains(over, `onclick="back"`) {
		t.Errorf("spectator's result panel: %s", over)
	}
	m := NewMenu("5+3")
	menu := renderHUD(t, HUDData{Screen: ScreenMenu, Presets: m.Views()})
	for _, doc := range []string{list, watching, over, menu} {
		for _, m := range regexp.MustCompile(`onclick="([^"]*)"`).FindAllStringSubmatch(doc, -1) {
			if !strings.Contains(" "+strings.Join(hudActions, " ")+" ", " "+m[1]+" ") {
				t.Errorf("unregistered handler %q", m[1])
			}
		}
	}
	if ScreenOf("spectate", "", "", false) != ScreenSpectate || ScreenOf("spectate", "", "", true) != ScreenOver ||
		ScreenOf("watch", "", "", false) != ScreenWatch || BackView("spectate") != "watch" || BackView("watch") != "" {
		t.Error("spectator screens/back navigation wrong")
	}
}
