package match

// GameView is what observers see of a room. Moves is the room's own slice:
// read it during the call, copy it to keep it.
type GameView struct {
	ID     string
	Config Config
	Moves  []string // UCI, from the configured start position
	State  State    // after the event (before the move, for Validate)
}

// Observer is the hook for plugins and persistence. A room calls it
// synchronously from its own goroutine, so one observer shared by many rooms
// is called concurrently and must be safe for that.
type Observer interface {
	Started(g GameView)
	// Validate runs before a human move is applied; a non-nil error rejects
	// the move (sent back as the state's Err) and the clock is not charged.
	// AI moves are not validated: a veto would stall the game.
	Validate(g GameView, uci string) error
	Moved(g GameView)
	Ended(g GameView)
}

// NopObserver implements Observer doing nothing; embed it to implement only
// the hooks you need.
type NopObserver struct{}

func (NopObserver) Started(GameView)                {}
func (NopObserver) Validate(GameView, string) error { return nil }
func (NopObserver) Moved(GameView)                  {}
func (NopObserver) Ended(GameView)                  {}

// Multi fans every call out to obs in order; the first veto wins.
func Multi(obs ...Observer) Observer { return multi(obs) }

type multi []Observer

func (m multi) Started(g GameView) {
	for _, o := range m {
		o.Started(g)
	}
}

func (m multi) Validate(g GameView, uci string) error {
	for _, o := range m {
		if err := o.Validate(g, uci); err != nil {
			return err
		}
	}
	return nil
}

func (m multi) Moved(g GameView) {
	for _, o := range m {
		o.Moved(g)
	}
}

func (m multi) Ended(g GameView) {
	for _, o := range m {
		o.Ended(g)
	}
}
