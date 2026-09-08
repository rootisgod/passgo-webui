package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func newRegressionServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &Server{cfg: &config.Config{Groups: []string{"original"}, VMGroups: map[string]string{}, VMTemplates: map[string]bool{}, CloudInitDir: filepath.Join(dir, "cloud-init"), PlaybooksDir: filepath.Join(dir, "playbooks")}, configPath: filepath.Join(dir, "config.json"), logger: logger, mp: multipass.NewClientWithRunner(logger, func(...string) (string, error) { return `{"info":{}}`, nil })}
}

func TestImportAcceptsLargerThanGlobalJSONLimit(t *testing.T) {
	s := newRegressionServer(t)
	data, _ := json.Marshal(configBundle{Version: 1, CloudInitTemplates: map[string]string{"large.yml": "#cloud-config\n#" + strings.Repeat("x", (1<<20)+100)}})
	req := httptest.NewRequest("POST", "/api/v1/config/import", bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	bodySizeLimitMiddleware(http.HandlerFunc(s.handleImportConfig)).ServeHTTP(rr, req)
	if rr.Code != 200 {
		t.Fatalf("unexpected %d %s", rr.Code, rr.Body.String())
	}
}

func TestRejectedImportLeavesConfigurationUnchanged(t *testing.T) {
	s := newRegressionServer(t)
	req := httptest.NewRequest("POST", "/api/v1/config/import", strings.NewReader(`{"version":1,"config":{"groups":["changed"],"proxy_rules":[{"id":"invalid"}]}}`))
	rr := httptest.NewRecorder()
	s.handleImportConfig(rr, req)
	if rr.Code != 400 || s.cfg.Groups[0] != "original" {
		t.Fatalf("unexpected status/state %d %+v", rr.Code, s.cfg.Groups)
	}
}

func TestConfigMutationsDoNotDeadlockDispatcher(t *testing.T) {
	for _, operation := range []string{"create", "rename", "delete", "assign", "template"} {
		t.Run(operation, func(t *testing.T) {
			s := newRegressionServer(t)
			s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return `{"info":{"vm1":{"state":"Stopped"}}}`, nil })
			el, err := NewEventLog(filepath.Join(t.TempDir(), "events.jsonl"), s.logger)
			if err != nil {
				t.Fatal(err)
			}
			defer el.Close()
			s.eventLog = el
			el.SetDispatcher(s)
			req := httptest.NewRequest("POST", "/api/v1/groups", strings.NewReader(`{"name":"new-group","vm":"vm1","group":"original","template":true}`))
			req.SetPathValue("name", "original")
			handler := s.handleCreateGroup
			switch operation {
			case "rename":
				handler = s.handleRenameGroup
			case "delete":
				handler = s.handleDeleteGroup
			case "assign":
				handler = s.handleAssignVmGroup
			case "template":
				handler = s.handleSetVMTemplate
				req.SetPathValue("name", "vm1")
			}
			rr := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); handler(rr, req) }()
			select {
			case <-done:
				if rr.Code != http.StatusOK {
					t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
				}
			case <-time.After(time.Second):
				t.Fatal("config mutation deadlocked the config lock")
			}
		})
	}
}

func TestImportClearsKeyWhenOriginChanges(t *testing.T) {
	for _, endpoint := range []string{"https://other.example/v1", "https://old.example:8443/v1"} {
		s := newRegressionServer(t)
		s.cfg.LLM = &config.LLMConfig{BaseURL: "https://old.example/v1", APIKey: "private-key"}
		err := s.importBundleLocked(configBundle{Config: &configExport{LLM: &llmConfigExport{BaseURL: endpoint, Model: "model"}}})
		if err != nil {
			t.Fatal(err)
		}
		if s.cfg.LLM.APIKey != "" {
			t.Fatal("credential followed changed endpoint")
		}
	}
}

func TestImportFileFailureRollsBackConfigurationAndEarlierFiles(t *testing.T) {
	s := newRegressionServer(t)
	if err := multipass.WritePlaybook(s.cfg.PlaybooksDir, "original.yml", "original"); err != nil {
		t.Fatal(err)
	}
	// All files must be validated before the original is overwritten.
	err := s.importBundleLocked(configBundle{Config: &configExport{Groups: []string{"changed"}}, Playbooks: map[string]string{"original.yml": "replacement", "../invalid.yml": "bad"}})
	if err == nil {
		t.Fatal("accepted invalid file")
	}
	content, _ := multipass.ReadPlaybook(s.cfg.PlaybooksDir, "original.yml")
	if content != "original" || s.cfg.Groups[0] != "original" {
		t.Fatal("failed import changed live state")
	}
}

func TestConfigSnapshotsDetachMutableValues(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.VMGroups["vm"] = "original"
	s.cfg.Schedules = []config.Schedule{{ID: "one", VMs: []string{"vm"}}}
	snapshot := s.configSnapshot()
	s.cfg.Groups[0] = "changed"
	s.cfg.VMGroups["vm"] = "changed"
	s.cfg.Schedules[0].VMs[0] = "changed"
	if snapshot.Groups[0] != "original" || snapshot.VMGroups["vm"] != "original" || snapshot.Schedules[0].VMs[0] != "vm" {
		t.Fatal("snapshot shares mutable storage")
	}
}

func TestConcurrentAuthExportAndConfigMutation(t *testing.T) {
	s := newRegressionServer(t)
	sessions := newSessionStore(time.Hour)
	defer sessions.Shutdown()
	handler := authMiddleware(sessions, s.configSnapshot, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 500; i++ {
			s.cfgMu.Lock()
			s.cfg.APITokens = []config.APIToken{{Hash: sha256Hex("test-token")}}
			s.cfg.VMGroups["vm"] = "original"
			s.cfg.VMDefaults = &config.VMDefaults{CPUs: 2, MemoryMB: 1024, DiskGB: 8}
			s.cfgMu.Unlock()
		}
	}()
	for i := 0; i < 100; i++ {
		req := httptest.NewRequest("GET", "/api/v1/tokens", nil)
		req.Header.Set("Authorization", "Bearer test-token")
		handler.ServeHTTP(httptest.NewRecorder(), req)
		s.handleExportConfig(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/config/export", nil))
		s.handleUpdateVMDefaults(httptest.NewRecorder(), httptest.NewRequest("PUT", "/api/v1/config/vm-defaults", strings.NewReader(`{"cpus":4,"memory_mb":2048,"disk_gb":20}`)))
	}
	<-done
}

func TestImportSaveFailureRestoresCommittedFiles(t *testing.T) {
	s := newRegressionServer(t)
	if err := multipass.WritePlaybook(s.cfg.PlaybooksDir, "original.yml", "original"); err != nil {
		t.Fatal(err)
	}
	// A directory cannot be replaced by the atomic config file rename.
	s.configPath = t.TempDir()
	err := s.importBundleLocked(configBundle{Config: &configExport{Groups: []string{"changed"}}, Playbooks: map[string]string{"original.yml": "replacement", "new.yml": "new"}})
	if err == nil {
		t.Fatal("expected save failure")
	}
	content, _ := multipass.ReadPlaybook(s.cfg.PlaybooksDir, "original.yml")
	if content != "original" || s.cfg.Groups[0] != "original" {
		t.Fatal("failed save changed live state")
	}
	if _, err := os.Stat(filepath.Join(s.cfg.PlaybooksDir, "new.yml")); !os.IsNotExist(err) {
		t.Fatalf("new file survived rollback: %v", err)
	}
}

func TestUploadEnforcesFileAndRequestLimits(t *testing.T) {
	// Prevent regressions from invoking a real Multipass installation.
	t.Setenv("PATH", t.TempDir())
	for _, size := range []int64{maxUploadFileSize + 1, maxUploadFileSize + maxRequestBodySize + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			s := newRegressionServer(t)
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			part, err := writer.CreateFormFile("file", "large.bin")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.CopyN(part, zeroReader{}, size); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/v1/vms/test-vm/files", &body)
			req.SetPathValue("name", "test-vm")
			req.Header.Set("Content-Type", writer.FormDataContentType())
			rr := httptest.NewRecorder()
			bodySizeLimitMiddleware(http.HandlerFunc(s.handleUploadFile)).ServeHTTP(rr, req)
			if rr.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
			}
		})
	}
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestGroupCleanupPreservesAssignmentsAddedDuringInventoryQuery(t *testing.T) {
	s := newRegressionServer(t)
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		// Simulate a launch completing while the older inventory is in flight.
		s.cfgMu.Lock()
		s.cfg.VMGroups["new-vm"] = "original"
		s.cfgMu.Unlock()
		return `{"info":{}}`, nil
	})
	s.handleListGroups(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/groups", nil))
	if s.cfg.VMGroups["new-vm"] != "original" {
		t.Fatal("old inventory erased a new assignment")
	}
}

func TestManualAnsibleRunAcceptsStoredPlaybookNames(t *testing.T) {
	s := newRegressionServer(t)
	if err := multipass.WritePlaybook(s.cfg.PlaybooksDir, "setup.prod.YML", "---"); err != nil {
		t.Fatal(err)
	}
	s.ansibleRunner.prepare = func(context.Context, string, []string) (*exec.Cmd, string, error) {
		return nil, "", fmt.Errorf("test ends after admission")
	}
	defer s.ansibleRunner.shutdown()
	rr := httptest.NewRecorder()
	s.handleRunPlaybook(rr, httptest.NewRequest("POST", "/api/v1/ansible/run", strings.NewReader(`{"playbook":"setup.prod.YML","vms":["vm1"]}`)))
	if rr.Code != http.StatusAccepted {
		t.Fatalf("stored playbook rejected: %d %s", rr.Code, rr.Body.String())
	}
}

func TestExportedGroupNamesCanBeImported(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.Groups = []string{"production.eu", "東京"}
	s.cfg.VMGroups["vm1"] = "東京"
	exported := httptest.NewRecorder()
	s.handleExportConfig(exported, httptest.NewRequest("GET", "/api/v1/config/export", nil))
	rr := httptest.NewRecorder()
	s.handleImportConfig(rr, httptest.NewRequest("POST", "/api/v1/config/import", exported.Body))
	if rr.Code != http.StatusOK {
		t.Fatalf("export cannot be restored: %d %s", rr.Code, rr.Body.String())
	}
}

func TestImportRestoresProfileGeneratedGroupAssignments(t *testing.T) {
	s := newRegressionServer(t)
	// Older profile launches assigned a label without inserting it into Groups.
	s.cfg.Groups = []string{}
	s.cfg.VMGroups["vm1"] = "agents"
	exported := httptest.NewRecorder()
	s.handleExportConfig(exported, httptest.NewRequest("GET", "/api/v1/config/export", nil))
	rr := httptest.NewRecorder()
	s.handleImportConfig(rr, httptest.NewRequest("POST", "/api/v1/config/import", exported.Body))
	if rr.Code != http.StatusOK {
		t.Fatalf("profile export cannot be restored: %d %s", rr.Code, rr.Body.String())
	}
	if !slices.Contains(s.cfg.Groups, "agents") || s.cfg.VMGroups["vm1"] != "agents" {
		t.Fatal("profile group was not reconciled")
	}
}
