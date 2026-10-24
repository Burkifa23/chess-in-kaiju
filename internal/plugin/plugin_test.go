package plugin

import (
	"errors"
	"testing"

	"chessinkaiju/internal/match"
)

type probe struct {
	match.NopObserver
	moved chan string
}

func (p *probe) Moved(g match.GameView) { p.moved <- g.ID }

type panicky struct{ match.NopObserver }

func (panicky) Validate(match.GameView, string) error { panic("boom") }
func (panicky) Moved(match.GameView)                  { panic("boom") }

func TestBuildPassesArgsAndRejectsUnknown(t *testing.T) {
	var got string
	Register("t-args", func(arg string) (match.Observer, error) { got = arg; return match.NopObserver{}, nil })
	if _, err := Build("t-args:some/dir"); err != nil || got != "some/dir" {
		t.Fatalf("err=%v arg=%q", err, got)
	}
	if _, err := Build("t-args,nope"); err == nil {
		t.Fatal("unknown plugin accepted")
	}
	Register("t-fails", func(string) (match.Observer, error) { return nil, errors.New("bad arg") })
	if _, err := Build("t-fails:x"); err == nil {
		t.Fatal("factory error swallowed")
	}
	if obs, err := Build(""); obs != nil || err != nil {
		t.Fatalf("empty spec = %v, %v; want nil, nil", obs, err)
	}
}

func TestDuplicateRegisterPanics(t *testing.T) {
	Register("t-dup", func(string) (match.Observer, error) { return match.NopObserver{}, nil })
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate name accepted")
		}
	}()
	Register("t-dup", func(string) (match.Observer, error) { return match.NopObserver{}, nil })
}

func TestPanickingPluginIsIsolated(t *testing.T) {
	p := &probe{moved: make(chan string, 1)}
	Register("t-panicky", func(string) (match.Observer, error) { return panicky{}, nil })
	Register("t-probe", func(string) (match.Observer, error) { return p, nil })
	obs, err := Build("t-panicky,t-probe")
	if err != nil {
		t.Fatal(err)
	}
	if err := obs.Validate(match.GameView{}, "e2e4"); err != nil {
		t.Fatalf("a panicking Validate must allow the move, got %v", err)
	}
	obs.Moved(match.GameView{ID: "g"})
	if <-p.moved != "g" {
		t.Fatal("plugin after the panicking one was skipped")
	}
}
