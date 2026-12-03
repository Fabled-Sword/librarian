package auth

import (
	"context"
	"time"

	"github.com/Fabled-Sword/librarian/internal/sched"
)

// sweepInterval is how often expired sessions and invites are deleted.
//
// Nothing depends on this for correctness — GetSessionUser and ClaimInvite both
// exclude expired rows in SQL — so it exists purely to stop the tables growing
// without bound. Hourly is far more often than necessary and still cheap.
const sweepInterval = time.Hour

// StartBackground launches the service's own goroutines. It returns
// immediately; everything it starts stops when ctx is cancelled, which is what
// makes a shutdown clean rather than a race against a half-finished sweep.
func (s *Service) StartBackground(ctx context.Context) {
	go s.announceSetupWindow(ctx)

	// FIELD BY FIELD, never `s.sweeper = sched.Loop{...}`: a Loop holds a
	// sync.Once, and assigning over it copies a lock.
	s.sweeper.Name = "auth sweep"
	s.sweeper.Interval = sweepInterval
	s.sweeper.Timeout = time.Minute
	s.sweeper.Logger = s.logger
	s.sweeper.Pass = s.sweep
	s.sweeper.StartBackground(ctx)

	go s.registerLimit.janitor(ctx)
}

// announceSetupWindow says, out loud, that the service will accept one
// unauthenticated account creation — and says so again when it stops.
//
// This is the only moment the service creates an account for someone who has
// proven nothing, so an operator has to be able to see it in the log rather
// than infer it. A security window nobody can observe is one nobody can reason
// about, and "was my port reachable during those fifteen minutes" is a question
// that gets asked after the fact, when only the log can answer it.
func (s *Service) announceSetupWindow(ctx context.Context) {
	open, closesAt, err := s.setupWindow(ctx)
	if err != nil {
		s.logger.Error("auth: could not evaluate the setup window", "err", err)
		return
	}
	if !open {
		// Either somebody has already registered, or the process has been up
		// longer than the window. Both are the ordinary steady state and not
		// worth a line at INFO.
		return
	}

	s.logger.Warn("auth: SETUP WINDOW OPEN — the first account created will be an administrator, and no invite is required",
		"closes_at", closesAt.Format(time.RFC3339),
		"closes_in", time.Until(closesAt).Round(time.Second).String())

	if sched.Sleep(ctx, time.Until(closesAt)) != nil {
		return
	}

	// Re-check rather than assume: somebody may have registered during the
	// window, in which case the interesting line is that the account exists,
	// not that the window lapsed.
	n, err := s.q.CountUsers(ctx)
	if err != nil {
		s.logger.Error("auth: could not confirm the setup window closed", "err", err)
		return
	}
	if n > 0 {
		s.logger.Info("auth: setup window closed — an administrator account exists; new users now need an invite")
		return
	}
	s.logger.Warn("auth: setup window closed with no account created — registration is shut. Restart the service to open a fresh window.")
}

// sweep deletes expired sessions and invites.
//
// The ticker, the deadline and the panic recovery are internal/sched's — this
// is only what a pass does. Each pass gets its own deadline there:
// without one a sweep blocked on a lock would hold its goroutine until the
// process died, and no later sweep would ever run.
func (s *Service) sweep(ctx context.Context) {
	if err := s.q.DeleteExpiredSessions(ctx); err != nil {
		s.logger.Warn("auth: session sweep failed", "err", err)
	}
	if err := s.q.DeleteExpiredInvites(ctx); err != nil {
		s.logger.Warn("auth: invite sweep failed", "err", err)
	}
	if err := s.q.DeleteStaleSignInFailures(ctx); err != nil {
		s.logger.Warn("auth: failed sign-in sweep failed", "err", err)
	}
}
