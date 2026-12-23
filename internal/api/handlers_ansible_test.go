package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/pkg/multipass"
	"gopkg.in/yaml.v3"
)

func TestAnsibleEmptyGroupCannotTargetEveryVM(t *testing.T) {
	s := newRegressionServer(t)
	defer s.ansibleRunner.shutdown()
	if err := multipass.WritePlaybook(s.cfg.PlaybooksDir, "main.yml", "---"); err != nil {
		t.Fatal(err)
	}
	s.cfg.VMGroups["unrelated"] = "other"
	for _, body := range []string{
		`{"playbook":"main.yml","groups":["original"]}`,
		`{"playbook":"main.yml","groups":["missing"]}`,
	} {
		w := httptest.NewRecorder()
		s.handleRunPlaybook(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest || s.ansibleRunner.getCurrent() != nil {
			t.Fatalf("an empty selection was admitted: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestAnsibleInventoryPreservesLabelsAndValues(t *testing.T) {
	s := newRegressionServer(t)
	const label = "research: team #1"
	s.cfg.Groups = []string{label}
	s.cfg.VMGroups["yes"] = label
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		return `{"info":{"yes":{"state":"Running","ipv4":["10.0.0.1"]},"other":{"state":"Running","ipv4":["10.0.0.2"]},"offline":{"state":"Stopped"}}}`, nil
	})
	r := httptest.NewRequest("GET", "/?vm=yes", nil)
	query := r.URL.Query()
	query.Set("user", "on")
	query.Set("ssh_key", `C:\Keys\dev #2`)
	r.URL.RawQuery = query.Encode()
	w := httptest.NewRecorder()
	s.handleAnsibleInventory(w, r)
	var data struct {
		All struct {
			Vars     map[string]string
			Hosts    map[string]map[string]string
			Children map[string]struct{ Hosts map[string]any }
		}
	}
	if err := yaml.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatalf("invalid inventory: %v\n%s", err, w.Body.String())
	}
	if data.All.Vars["ansible_ssh_private_key_file"] != `C:\Keys\dev #2` || data.All.Vars["ansible_user"] != "on" || len(data.All.Hosts) != 1 || data.All.Hosts["yes"]["ansible_host"] != "10.0.0.1" || len(data.All.Children[label].Hosts) != 1 {
		t.Fatalf("incorrect inventory: %s", w.Body.String())
	}
}

func TestInventoryDownloadNeverWidensInvalidSelection(t *testing.T) {
	s := newRegressionServer(t)
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		return `{"info":{"other":{"state":"Running","ipv4":["10.0.0.2"]},"offline":{"state":"Stopped"}}}`, nil
	})
	for _, tc := range []struct {
		query  string
		status int
	}{{"/?vm=", 400}, {"/?vm=bad+name", 400}, {"/?vm=offline", 409}, {"/?vm=missing", 409}, {"/", 200}} {
		w := httptest.NewRecorder()
		s.handleAnsibleInventory(w, httptest.NewRequest("GET", tc.query, nil))
		if w.Code != tc.status || strings.Contains(w.Body.String(), "10.0.0.2") != (tc.status == 200) {
			t.Errorf("%s: got %d %s", tc.query, w.Code, w.Body.String())
		}
	}
}

func TestAnsibleStreamReportsZeroExitCodeAndBlankLines(t *testing.T) {
	for _, code := range []int{0, 2} {
		s := newRegressionServer(t)
		run := &ansibleRun{Status: "running"}
		s.ansibleRunner.current = run
		run.addLine("hello")
		run.addLine("")
		run.finish(code)
		w := httptest.NewRecorder()
		s.handleAnsibleRunOutput(w, httptest.NewRequest("GET", "/", nil))
		var lines []string
		var done bool
		for _, line := range strings.Split(w.Body.String(), "\n") {
			payload, ok := strings.CutPrefix(line, "data: ")
			if !ok {
				continue
			}
			var event struct {
				Type     string  `json:"type"`
				ExitCode *int    `json:"exit_code"`
				Content  *string `json:"content"`
			}
			if err := json.Unmarshal([]byte(payload), &event); err != nil {
				t.Fatal(err)
			}
			if event.Type == "output" && event.Content != nil {
				lines = append(lines, *event.Content)
			}
			if event.Type == "done" && event.ExitCode != nil && *event.ExitCode == code {
				done = true
			}
		}
		if !done || !slices.Equal(lines, []string{"hello", ""}) {
			t.Errorf("missing completion or output for exit %d: %s", code, w.Body.String())
		}
	}
}

func TestStaleAnsibleControlsCannotAffectNextRun(t *testing.T) {
	s := newRegressionServer(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	run := &ansibleRun{ID: "current", Status: "running", ctx: ctx, cancel: cancel}
	s.ansibleRunner.current = run
	s.ansibleRunner.busy = true
	w := httptest.NewRecorder()
	s.handleCancelAnsibleRun(w, httptest.NewRequest("DELETE", "/?id=old", nil))
	if w.Code != http.StatusNotFound || ctx.Err() != nil {
		t.Fatal("stale tab cancelled a newer run")
	}
	w = httptest.NewRecorder()
	s.handleAnsibleRunOutput(w, httptest.NewRequest("GET", "/?id=old", nil))
	if w.Code != http.StatusConflict {
		t.Fatal("stale stream replayed a different job")
	}
	w = httptest.NewRecorder()
	s.handleCancelAnsibleRun(w, httptest.NewRequest("DELETE", "/?id=current", nil))
	if w.Code != http.StatusOK || ctx.Err() == nil {
		t.Fatal("could not cancel matching job")
	}
	run.finish(1)
	s.ansibleRunner.busy = false
	w = httptest.NewRecorder()
	s.handleClearAnsibleRun(w, httptest.NewRequest("POST", "/?id=old", nil))
	if w.Code != http.StatusConflict || s.ansibleRunner.getCurrent() != run {
		t.Fatal("stale tab cleared a newer run or received an incorrect success response")
	}
	w = httptest.NewRecorder()
	s.handleClearAnsibleRun(w, httptest.NewRequest("POST", "/?id=current", nil))
	if w.Code != http.StatusOK || s.ansibleRunner.getCurrent() != nil {
		t.Fatal("matching completed job could not be cleared")
	}
}
