package api

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
)

const maxHistoryEntries = 50

var errScheduleBusy = errors.New("schedule is already running or the server is shutting down")

type historyEntry struct {
	Timestamp    string   `json:"timestamp"`
	ScheduleID   string   `json:"schedule_id"`
	ScheduleName string   `json:"schedule_name"`
	Action       string   `json:"action"`
	Targets      []string `json:"targets"`
	Result       string   `json:"result"` // "success", "partial", "failed", "no_targets", "queued"
	Errors       []string `json:"errors,omitempty"`
}

type scheduler struct {
	server   *Server
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	mu       sync.Mutex
	workers  sync.WaitGroup
	active   map[string]bool
	lastFire map[string]time.Time
	history  []historyEntry
}

func newScheduler(s *Server) *scheduler {
	ctx, cancel := context.WithCancel(context.Background())
	return &scheduler{
		server: s, ctx: ctx, cancel: cancel,
		active:   make(map[string]bool),
		lastFire: make(map[string]time.Time),
	}
}

func (sc *scheduler) start() {
	sc.done = make(chan struct{})
	go sc.run(sc.ctx)
}

func (sc *scheduler) stop() {
	// Close admission before waiting on any automatic or manual jobs.
	sc.mu.Lock()
	sc.cancel()
	sc.mu.Unlock()
	if sc.done != nil {
		<-sc.done
	}
	sc.workers.Wait()
}

func (sc *scheduler) run(ctx context.Context) {
	defer close(sc.done)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			sc.tick(now)
		}
	}
}

func (sc *scheduler) tick(now time.Time) {
	cfg := sc.server.configSnapshot()
	var due []config.Schedule
	for _, sched := range cfg.Schedules {
		if sched.Enabled && sc.timeMatches(sched, now.Hour(), now.Minute(), int(now.Weekday())) && sc.reserve(sched.ID, now) {
			due = append(due, sched)
		}
	}
	if len(due) == 0 {
		return
	}
	// Keep same-tick jobs in configuration order. A slow CLI invocation
	// must not prevent the ticker from noticing the next minute's jobs.
	go func() {
		for _, sched := range due {
			sc.execute(sched, cfg.VMGroups, "scheduler")
		}
	}()
}

func (sc *scheduler) timeMatches(sched config.Schedule, hour, min, weekday int) bool {
	parts := strings.Split(sched.Time, ":")
	if len(parts) != 2 {
		return false
	}
	schedHour, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	schedMin, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	if schedHour != hour || schedMin != min {
		return false
	}
	for _, d := range sched.Days {
		if d == weekday {
			return true
		}
	}
	return false
}

// A zero time denotes an explicit Run Now. Both trigger paths share
// admission, but only automatic triggers are limited to once per minute.
func (sc *scheduler) reserve(id string, now time.Time) bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if sc.ctx.Err() != nil || sc.active[id] {
		return false
	}
	if !now.IsZero() {
		minute := now.Truncate(time.Minute)
		if sc.lastFire[id].Equal(minute) {
			return false
		}
		sc.lastFire[id] = minute
	}
	sc.active[id] = true
	sc.workers.Add(1)
	return true
}

func (sc *scheduler) release(id string) {
	sc.mu.Lock()
	delete(sc.active, id)
	sc.mu.Unlock()
	sc.workers.Done()
}

func (sc *scheduler) runNow(id string) (historyEntry, error) {
	cfg := sc.server.configSnapshot()
	sched, _ := cfg.GetSchedule(id)
	if sched == nil {
		return historyEntry{}, fmt.Errorf("schedule %q %w", id, config.ErrNotFound)
	}
	if !sc.reserve(id, time.Time{}) {
		return historyEntry{}, errScheduleBusy
	}
	return sc.execute(*sched, cfg.VMGroups, "user"), nil
}

func scheduleTargets(sched config.Schedule, vmGroups map[string]string) []string {
	var targets []string
	if sched.Group != "" {
		for vm, group := range vmGroups {
			if group == sched.Group {
				targets = append(targets, vm)
			}
		}
		slices.Sort(targets)
		return targets
	}
	seen := make(map[string]bool, len(sched.VMs))
	for _, vm := range sched.VMs {
		if !seen[vm] {
			seen[vm] = true
			targets = append(targets, vm)
		}
	}
	return targets
}

func (sc *scheduler) addHistory(entry historyEntry) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.history = append(sc.history, entry)
	if len(sc.history) > maxHistoryEntries {
		sc.history = sc.history[len(sc.history)-maxHistoryEntries:]
	}
}

func (sc *scheduler) getHistory() []historyEntry {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	// Return reversed copy (most recent first)
	result := make([]historyEntry, len(sc.history))
	for i, h := range sc.history {
		result[len(sc.history)-1-i] = h
	}
	return result
}

// execute owns a reservation and records exactly the outcome returned to
// the caller. An accepted playbook has its own later completion event.
func (sc *scheduler) execute(sched config.Schedule, vmGroups map[string]string, actor string) historyEntry {
	defer sc.release(sched.ID)
	entry := historyEntry{
		ScheduleID: sched.ID, ScheduleName: sched.Name, Action: sched.Action,
		Targets: scheduleTargets(sched, vmGroups),
	}
	switch {
	case sc.ctx.Err() != nil:
		entry.Result = "failed"
		entry.Errors = []string{"server is shutting down"}
	case len(entry.Targets) == 0:
		entry.Result = "no_targets"
	case sched.Action == "playbook":
		if sc.server.ansibleRunner.enqueue(sched.Playbook, entry.Targets, actor) {
			entry.Result = "queued"
		} else {
			entry.Result = "failed"
			entry.Errors = []string{"playbook runner is shutting down"}
		}
	case sched.Action == "start" || sched.Action == "stop":
		entry.Result = "success"
		mp := sc.server.mp.WithContext(sc.ctx)
		for _, vm := range entry.Targets {
			var err error
			switch {
			case sched.Action == "stop":
				err = mp.StopVM(vm)
			case sc.server.isVMTemplate(vm):
				err = errors.New(sc.server.templateProtectedError("starting"))
			default:
				err = mp.StartVM(vm)
			}
			if err != nil {
				entry.Errors = append(entry.Errors, vm+": "+err.Error())
			}
		}
		if len(entry.Errors) == len(entry.Targets) {
			entry.Result = "failed"
		} else if len(entry.Errors) > 0 {
			entry.Result = "partial"
		}
	default:
		entry.Result = "failed"
		entry.Errors = []string{"unknown schedule action"}
	}

	entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	sc.addHistory(entry)
	detail := strings.Join(entry.Targets, ", ")
	if len(entry.Errors) > 0 {
		detail += "; errors: " + strings.Join(entry.Errors, "; ")
		sc.server.logger.Warn("scheduled action failed", "id", sched.ID, "errors", entry.Errors)
	}
	sc.server.eventLog.EmitEvent("schedule", sched.Action, actor, sched.Name, entry.Result, detail)
	return entry
}
