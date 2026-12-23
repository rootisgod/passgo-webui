package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestLaunchRequestUsesAdvertisedResourceFields(t *testing.T) {
	for _, body := range []string{
		`{"name":"vm-one","profile":"p","memory_mb":4096,"disk_gb":21,"cloud_init":"","network":"","playbook":""}`,
		`{"name":"vm-one","profile":"p","memoryMB":4096,"diskGB":21,"cloudInit":"","network":"","playbook":""}`,
	} {
		s := newRegressionServer(t)
		s.launches = newLaunchTracker()
		t.Cleanup(s.launches.shutdown)
		s.cfg.Profiles = []config.Profile{{ID: "p", Name: "dev", Release: "22.04", CPUs: 5, Network: "bridged", CloudInit: "builtin:unused.yml", Playbook: "unused.yml"}}
		s.cfg.VMDefaults = &config.VMDefaults{CPUs: 2, MemoryMB: 1024, DiskGB: 8}
		calls := make(chan []string, 1)
		s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
			calls <- args
			return "", nil
		})
		w := httptest.NewRecorder()
		s.handleCreateVM(w, httptest.NewRequest("POST", "/api/v1/vms", strings.NewReader(body)))
		if w.Code != http.StatusAccepted {
			t.Errorf("launch rejected: %d %s", w.Code, w.Body.String())
			continue
		}
		select {
		case args := <-calls:
			want := []string{"launch", "--name", "vm-one", "--cpus", "5", "--memory", "4096M", "--disk", "21G", "22.04"}
			if !reflect.DeepEqual(args, want) {
				t.Errorf("launch args = %v, want %v", args, want)
			}
		case <-time.After(time.Second):
			t.Fatal("launch never started")
		}
	}
}

func TestConcurrentCreateAndCloneCannotReplaceAnActiveLaunch(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var count atomic.Int32
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		count.Add(1)
		started <- struct{}{}
		<-release
		return "", errors.New("expected launch failure")
	})
	defer close(release)
	create := func() int {
		w := httptest.NewRecorder()
		s.handleCreateVM(w, httptest.NewRequest("POST", "/api/v1/vms", strings.NewReader(`{"name":"same"}`)))
		return w.Code
	}
	if create() != http.StatusAccepted {
		t.Fatal("initial create failed")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("create did not start")
	}
	r := httptest.NewRequest("DELETE", "/", nil)
	r.SetPathValue("name", "same")
	w := httptest.NewRecorder()
	s.handleDismissLaunch(w, r)
	if len(s.launches.list()) != 1 || w.Code != http.StatusConflict {
		t.Error("active launch could be dismissed")
	}
	if result, err := s.executeTool("create_vm", `{"name":"same"}`); err != nil || !strings.Contains(result, "already in progress") {
		t.Errorf("chat create could replace an active launch: %q, %v", result, err)
	}
	if create() != http.StatusConflict {
		t.Error("duplicate create accepted")
	}
	r = httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"same"}`))
	r.SetPathValue("name", "source")
	w = httptest.NewRecorder()
	s.handleCloneVM(w, r)
	if w.Code != http.StatusConflict || count.Load() != 1 {
		t.Error("clone could replace an active launch")
	}
}

func TestLongLaunchFailureRemainsVisible(t *testing.T) {
	tracker := newLaunchTracker()
	defer tracker.shutdown()
	tracker.launches["slow"] = &LaunchStatus{Name: "slow", Status: "launching", Started: time.Now().Add(-8 * time.Minute)}
	tracker.fail("slow", "late failure")
	if list := tracker.list(); len(list) != 1 || list[0].Status != "failed" {
		t.Fatal("a long launch hid its error immediately")
	}
	tracker.dismiss("slow")
	if len(tracker.list()) != 0 {
		t.Fatal("failed launch could not be dismissed")
	}
}

func TestChunkedOptionalBodiesAreHonored(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	calls := make(chan []string, 3)
	s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
		calls <- args
		return "", nil
	})
	r := httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"requested"}`))
	r.ContentLength = -1
	r.SetPathValue("name", "source")
	w := httptest.NewRecorder()
	s.handleCloneVM(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatal(w.Body.String())
	}
	select {
	case args := <-calls:
		if !reflect.DeepEqual(args, []string{"clone", "source", "--name", "requested"}) {
			t.Fatalf("ignored clone body: %v", args)
		}
	case <-time.After(time.Second):
		t.Fatal("no clone call")
	}
}

func TestLaunchShutdownWaitsAndRefusesNewWork(t *testing.T) {
	tracker := newLaunchTracker()
	finished := make(chan struct{})
	if !tracker.start("pending", func() {
		<-tracker.ctx.Done()
		close(finished)
	}) {
		t.Fatal("launch rejected")
	}
	tracker.shutdown()
	select {
	case <-finished:
	default:
		t.Fatal("shutdown returned before launch finished")
	}
	if tracker.start("other", func() {}) {
		t.Error("accepted launch during shutdown")
	}
}

func TestAutomaticCloneNamesRespectLengthLimit(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	source := strings.Repeat("a", 63)
	got, err := s.nextCloneName(t.Context(), source)
	if err != nil || len(got) != 63 || !strings.HasSuffix(got, "-clone1") || multipass.ValidateVMName(got) != nil {
		t.Fatalf("invalid clone destination %q: %v", got, err)
	}
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return "", errors.New("unavailable") })
	if _, err = s.nextCloneName(t.Context(), source); err == nil {
		t.Fatal("picked a clone destination without an inventory")
	}
}
