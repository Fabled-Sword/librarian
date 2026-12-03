package enrich

import (
	"errors"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Reach is how a pass that asks one provider row by row fared with it, and
// the rule for when it stops asking. It is embedded in the reports of the
// catalogue, audio and Hardcover passes, so each stops the same way and
// reports it under the same names.
type Reach struct {
	// Unreachable could not be asked. Left as they are, so the next run asks
	// again.
	Unreachable int `json:"unreachable"`
	// Unconfigured says the provider is off or has no key, so nothing was
	// asked.
	Unconfigured bool `json:"unconfigured"`
	// Stopped says the run gave up early because the provider could not be
	// reached giveUpAfter times in a row.
	Stopped bool   `json:"stopped"`
	Error   string `json:"error,omitempty"`

	inARow int
}

// failed counts one provider error and reports whether the pass should stop:
// at once for a provider that is not configured, or after giveUpAfter errors
// in a row. A provider that has gone away costs one run's patience, not a
// call per book on the shelf.
func (r *Reach) failed(err error) bool {
	if errors.Is(err, providers.ErrUnconfigured) {
		r.Unconfigured = true
		return true
	}
	r.Unreachable++
	r.inARow++
	if r.inARow >= giveUpAfter {
		r.Stopped = true
		r.Error = err.Error()
		return true
	}
	return false
}

// answered is a call the provider replied to, which forgives the errors
// before it.
func (r *Reach) answered() { r.inARow = 0 }
