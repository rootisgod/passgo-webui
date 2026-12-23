package api

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

// LaunchStatus tracks the state of an async VM launch or clone.
type LaunchStatus struct {
	Name     string    `json:"name"`
	Status   string    `json:"status"` // "launching", "failed"
	Error    string    `json:"error,omitempty"`
	Started  time.Time `json:"started"`
	failedAt time.Time
}

type launchTracker struct {
	mu       sync.Mutex
	launches map[string]*LaunchStatus
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
}

func newLaunchTracker() *launchTracker {
	ctx, cancel := context.WithCancel(context.Background())
	return &launchTracker{launches: make(map[string]*LaunchStatus), ctx: ctx, cancel: cancel}
}

// Reserve the destination under the same lock for creates and clones.
// A retry may replace a failed operation, but never a running one.
func (lt *launchTracker) start(name string, run func()) bool {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if lt.ctx.Err() != nil {
		return false
	}
	if current := lt.launches[name]; current != nil && current.Status == "launching" {
		return false
	}
	lt.pruneLocked()
	lt.launches[name] = &LaunchStatus{Name: name, Status: "launching", Started: time.Now()}
	lt.wg.Go(run)
	return true
}

type launchJob struct {
	name, action, actor, detail string
}

// REST launches outlive the request that queued them. Chat launches also
// observe chat cancellation. All launches stop during server shutdown.
// A nil channel means the reservation was refused. REST callers can ignore
// the result, while chat callers can wait for completion and send progress.
func (s *Server) startLaunch(parent context.Context, job launchJob, run func(*multipass.Client) error) <-chan error {
	name, action := job.name, job.action
	lt := s.launches
	done := make(chan error, 1)
	if !lt.start(name, func() {
		ctx, cancel := context.WithCancel(parent)
		stop := context.AfterFunc(lt.ctx, cancel)
		defer stop()
		defer cancel()
		var err error
		defer func() {
			if rec := recover(); rec != nil {
				err = fmt.Errorf("panic during VM %s: %v", action, rec)
			}
			if err != nil {
				s.logger.Error("VM operation failed", "action", action, "name", name, "err", err)
				lt.fail(name, err.Error())
				s.eventLog.EmitEvent("vm", action, job.actor, name, "failed", err.Error())
			} else {
				lt.complete(name)
				s.eventLog.EmitEvent("vm", action, job.actor, name, "success", job.detail)
			}
			done <- err
			close(done)
		}()
		err = run(s.mp.WithContext(ctx))
	}) {
		return nil
	}
	return done
}

func (lt *launchTracker) shutdown() {
	lt.mu.Lock()
	lt.cancel()
	lt.mu.Unlock()
	lt.wg.Wait()
}

func (lt *launchTracker) complete(name string) {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	delete(lt.launches, name)
}

func (lt *launchTracker) fail(name string, err string) {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if ls, ok := lt.launches[name]; ok {
		ls.Status = "failed"
		ls.Error = err
		ls.failedAt = time.Now()
	}
}

// Dismissal is idempotent for errors that have already aged out.
func (lt *launchTracker) dismiss(name string) bool {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	if ls := lt.launches[name]; ls != nil && ls.Status == "launching" {
		return false
	}
	delete(lt.launches, name)
	return true
}

func (lt *launchTracker) pruneLocked() {
	for name, ls := range lt.launches {
		if ls.Status == "failed" && time.Since(ls.failedAt) > 5*time.Minute {
			delete(lt.launches, name)
		}
	}
}

func (lt *launchTracker) list() []LaunchStatus {
	lt.mu.Lock()
	defer lt.mu.Unlock()
	lt.pruneLocked()
	result := make([]LaunchStatus, 0, len(lt.launches))
	for _, ls := range lt.launches {
		result = append(result, *ls)
	}
	slices.SortFunc(result, func(a, b LaunchStatus) int { return a.Started.Compare(b.Started) })
	return result
}
