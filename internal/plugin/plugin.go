// Package plugin is the server's hook system. A plugin is a Go package that
// registers a factory in init(), like database/sql drivers; cmd/kaiju-server
// imports it and enables it by name with -plugins. Plugins see every game
// through match.Observer and can veto human moves.
//
//	func init() {
//		plugin.Register("mine", func(arg string) (match.Observer, error) { ... })
//	}
//
// A plugin's hooks are called from many room goroutines at once, so it must
// be safe for concurrent use. A panic inside a plugin is recovered and
// logged; for Validate it allows the move.
package plugin

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"chessinkaiju/internal/match"
)

// Factory builds a plugin from the text after "name:" in the -plugins spec.
type Factory func(arg string) (match.Observer, error)

var (
	mu        sync.Mutex
	factories = map[string]Factory{}
)

// Register makes a plugin available by name. It panics on a duplicate name.
func Register(name string, f Factory) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := factories[name]; dup {
		panic("plugin: Register called twice for " + name)
	}
	factories[name] = f
}

// Build enables the plugins in spec, e.g. "gamelog:./pgn,bookonly:book.txt",
// and returns them as one observer (nil if spec is empty).
func Build(spec string) (match.Observer, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, nil
	}
	var obs []match.Observer
	for _, item := range strings.Split(spec, ",") {
		name, arg, _ := strings.Cut(strings.TrimSpace(item), ":")
		mu.Lock()
		f := factories[name]
		mu.Unlock()
		if f == nil {
			return nil, fmt.Errorf("plugin: unknown plugin %q", name)
		}
		o, err := f(arg)
		if err != nil {
			return nil, fmt.Errorf("plugin %s: %w", name, err)
		}
		obs = append(obs, safe{name, o})
	}
	return match.Multi(obs...), nil
}

// safe keeps one bad plugin from taking down a room.
type safe struct {
	name string
	o    match.Observer
}

func (s safe) guard(hook string) {
	if r := recover(); r != nil {
		slog.Error("plugin panicked", "plugin", s.name, "hook", hook, "panic", r)
	}
}

func (s safe) Started(g match.GameView) {
	defer s.guard("Started")
	s.o.Started(g)
}

func (s safe) Validate(g match.GameView, uci string) (err error) {
	defer s.guard("Validate") // err stays nil: a broken plugin must not block play
	return s.o.Validate(g, uci)
}

func (s safe) Moved(g match.GameView) {
	defer s.guard("Moved")
	s.o.Moved(g)
}

func (s safe) Ended(g match.GameView) {
	defer s.guard("Ended")
	s.o.Ended(g)
}
