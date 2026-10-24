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
