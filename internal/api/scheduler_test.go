package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func runScheduleRequest(s *Server, id string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.handleRunScheduleNow(w, r)
	return w
}

func TestRunNowReportsTheRecordedOutcome(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sched config.Schedule
		calls []string
		want  string
	}{
		{"empty group", config.Schedule{Action: "start", Group: "empty"}, nil, "no_targets"},
		{"duplicate names", config.Schedule{Action: "start", VMs: []string{"one", "one"}}, []string{"one"}, "success"},
		{"failed", config.Schedule{Action: "stop", VMs: []string{"bad"}}, []string{"bad"}, "failed"},
		{"partial", config.Schedule{Action: "start", VMs: []string{"one", "base", "bad"}}, []string{"one", "bad"}, "partial"},
		{"playbook", config.Schedule{Action: "playbook", VMs: []string{"one"}, Playbook: "main.yml"}, nil, "queued"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRegressionServer(t)
			s.scheduler = newScheduler(s)
			t.Cleanup(s.scheduler.stop)
			s.cfg.VMTemplates["base"] = true
			tc.sched.ID, tc.sched.Name = "now", tc.name
			s.cfg.Schedules = []config.Schedule{tc.sched}
			s.ansibleRunner.busy = true // retain submitted jobs without starting a subprocess
			var calls []string
			s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
				calls = append(calls, args[1])
				if args[1] == "bad" {
					return "", errors.New("unavailable")
				}
				return "", nil
			})
			w := runScheduleRequest(s, "now")
			var got historyEntry
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Result != tc.want {
				t.Errorf("wanted %s, got %d %s", tc.want, w.Code, w.Body)
			}
			if !slices.Equal(calls, tc.calls) {
				t.Errorf("operated on %v, want %v", calls, tc.calls)
			}
			history := s.scheduler.getHistory()
			if len(history) != 1 || history[0].Result != tc.want || !slices.Equal(history[0].Errors, got.Errors) || !slices.Equal(history[0].Targets, got.Targets) {
				t.Errorf("history does not match response: %+v", history)
			}
			if tc.want == "queued" && len(s.ansibleRunner.getQueue()) != 1 {
				t.Error("no playbook was queued")
			}
			if w := runScheduleRequest(s, "missing"); w.Code != http.StatusNotFound {
				t.Errorf("missing schedule returned %d", w.Code)
			}
		})
	}
}

func TestSlowScheduleDoesNotBlockTheNextMinuteOrRunTwice(t *testing.T) {
	s := newRegressionServer(t)
	sc := newScheduler(s)
	s.scheduler = sc
	defer sc.stop()
	now := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	s.cfg.Schedules = []config.Schedule{
		{ID: "slow", Enabled: true, Time: "08:00", Days: []int{1}, Action: "start", VMs: []string{"one"}},
		{ID: "next", Enabled: true, Time: "08:01", Days: []int{1}, Action: "start", VMs: []string{"two"}},
		{ID: "off", Enabled: false, Time: "08:01", Days: []int{1}, Action: "start", VMs: []string{"three"}},
	}
	// Pretend the first start is still in the CLI when the next minute arrives.
	block := make(chan struct{})
	release := sync.OnceFunc(func() { close(block) })
	defer release()
	starts := make(chan string, 8)
	s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
		starts <- args[1]
		if args[1] == "one" {
			<-block
		}
		return "", nil
	})
	expectStart := func(want string) {
		t.Helper()
		select {
		case got := <-starts:
			if got != want {
				t.Fatalf("started %s, wanted %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("scheduler missed %s", want)
		}
	}
	returned := make(chan struct{})
	go func() { sc.tick(now); close(returned) }()
	expectStart("one")
	select {
	case <-returned:
	case <-time.After(3 * time.Second):
		t.Fatal("slow CLI command blocked the timer")
	}
	if w := runScheduleRequest(s, "slow"); w.Code != http.StatusConflict {
		t.Fatalf("Run Now overlapped an active schedule: %d", w.Code)
	}
	sc.tick(now.Add(30 * time.Second))
	sc.tick(now.Add(time.Minute))
	expectStart("two")
	release()
	sc.workers.Wait()
	sc.tick(now.Add(90 * time.Second))
	sc.workers.Wait()
	if len(starts) > 0 || len(sc.getHistory()) != 2 {
		t.Error("scheduled job fired twice or a disabled job ran")
	}
}
