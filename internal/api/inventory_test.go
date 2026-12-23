package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestOverviewUsesOneInventoryAndPrunesMissingVMs(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	s.cfg.Password = "hidden-password"
	s.cfg.LLM = &config.LLMConfig{APIKey: "hidden-api-key"}
	s.cfg.APITokens = []config.APIToken{{Hash: "hidden-token-hash"}}
	s.cfg.Profiles = []config.Profile{{ID: "dev", Name: "Development"}}
	s.cfg.VMTemplates["gone"] = true
	s.cfg.VMTemplates["base"] = true
	s.cfg.VMGroups["gone"] = "original"
	s.cfg.VMGroups["base"] = "original"
	calls := 0
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		calls++
		return `{"info":{"base":{"state":"Stopped"}}}`, nil
	})
	w := httptest.NewRecorder()
	s.handleOverview(w, httptest.NewRequest("GET", "/api/v1/overview", nil))
	if calls != 1 || w.Code != http.StatusOK || strings.Contains(w.Body.String(), "hidden-") {
		t.Fatalf("requests=%d status=%d, check overview fields", calls, w.Code)
	}
	var data overviewResponse
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.VMs) != 1 || data.VMs[0].Name != "base" || len(data.Templates) != 1 || !data.Templates["base"] || len(data.VMGroups) != 1 || data.VMGroups["base"] != "original" || len(data.Profiles) != 1 {
		t.Fatalf("inconsistent overview: %+v", data)
	}
	saved, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.VMGroups, data.VMGroups) || !reflect.DeepEqual(saved.VMTemplates, data.Templates) || len(saved.APITokens) != 1 {
		t.Fatal("cleanup was not persisted correctly")
	}
}

func TestInventoryKeepsMetadataOnPartialResults(t *testing.T) {
	for _, result := range []struct{ info, list string }{
		{`{"errors":["offline"],"info":{}}`, ""}, {`{}`, ""}, {`null`, ""},
		{"", `{"errors":["offline"],"list":[]}`}, {"", `{}`},
		{`{"info":{"": {"state":"Running"}}}`, ""}, {`{"info":{"bad":null}}`, ""},
		{"", `{"list":[{}]}`}, {"", `{"list":[{"name":"bad"}]}`},
		{"", `{"list":[{"name":"dup","state":"Running"},{"name":"dup","state":"Stopped"}]}`},
	} {
		s := newRegressionServer(t)
		s.cfg.VMTemplates["base"] = true
		s.cfg.VMGroups["base"] = "original"
		s.mp = multipass.NewClientWithRunner(s.logger, func(args ...string) (string, error) {
			if args[0] == "list" {
				return result.list, nil
			}
			if result.info == "" {
				return "", errors.New("info failed")
			}
			return result.info, nil
		})
		_, cfg, err := s.inventory(t.Context())
		if err == nil || !cfg.VMTemplates["base"] || cfg.VMGroups["base"] != "original" || !s.cfg.VMTemplates["base"] {
			t.Errorf("bad inventory %+v discarded metadata or reported success", result)
		}
	}
}

func TestTemplateLookupDoesNotLockConfigDuringInventory(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.VMTemplates["base"] = true
	started := make(chan struct{})
	release := make(chan struct{})
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
		close(started)
		<-release
		return `{"info":{}}`, nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.handleListVMTemplates(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/v1/vm-templates", nil))
	}()
	<-started
	updated := make(chan error, 1)
	go func() {
		updated <- s.updateConfig(func(next *config.Config) error {
			next.VMTemplates["new-vm"] = true
			return nil
		})
	}()
	select {
	case err := <-updated:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(2 * time.Second):
		t.Error("VM inventory blocked config changes")
	}
	close(release)
	<-done
	if !s.configSnapshot().VMTemplates["new-vm"] {
		t.Fatal("old inventory erased new template tag")
	}
}

func TestProfileGroupCreatedAlongWithAssignment(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.Password = "test"
	s.cfg.Profiles = []config.Profile{{ID: "dev", Group: "agents"}}
	for _, vm := range []string{"agent1", "agent2"} {
		if err := s.assignProfileGroup(vm, "dev"); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Groups, []string{"original", "agents"}) || cfg.VMGroups["agent1"] != "agents" || cfg.VMGroups["agent2"] != "agents" {
		t.Fatal("profile group is missing or duplicated")
	}
}

func TestFinishingLaunchFollowsGroupChanges(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.Profiles = []config.Profile{{ID: "dev", Group: "original"}}
	if err := s.cfg.RenameGroup("original", "renamed"); err != nil {
		t.Fatal(err)
	}
	if err := s.assignProfileGroup("vm1", "dev"); err != nil {
		t.Fatal(err)
	}
	if s.cfg.VMGroups["vm1"] != "renamed" {
		t.Fatal("finishing launch did not follow the rename")
	}
	if err := s.cfg.DeleteGroup("renamed"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"dev", "deleted-profile"} {
		if err := s.assignProfileGroup("vm2", id); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.cfg.Groups) != 0 || len(s.cfg.VMGroups) != 0 {
		t.Fatal("finishing launch recreated a removed group")
	}
}

func TestOverviewReturnsLocalConfigurationWhenMultipassIsOffline(t *testing.T) {
	s := newRegressionServer(t)
	s.launches = newLaunchTracker()
	t.Cleanup(s.launches.shutdown)
	s.cfg.VMTemplates["base"] = true
	s.cfg.VMGroups["base"] = "original"
	s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) { return "", errors.New("daemon is offline") })
	rr := httptest.NewRecorder()
	s.handleOverview(rr, httptest.NewRequest("GET", "/", nil))
	var response overviewResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if rr.Code != http.StatusOK || response.VMs != nil || !strings.Contains(response.InventoryError, "offline") || !response.Templates["base"] || response.VMGroups["base"] != "original" {
		t.Errorf("unexpected offline response: %d %s", rr.Code, rr.Body.String())
	}
}
