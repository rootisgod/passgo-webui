package api

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func TestFailedConfigSaveDoesNotPublishChanges(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler func(*Server, http.ResponseWriter, *http.Request)
		body    string
	}{
		{"group", (*Server).handleRenameGroup, `{"name":"renamed"}`},
		{"token creation", (*Server).handleCreateToken, `{"name":"new"}`},
		{"token revocation", (*Server).handleDeleteToken, ""},
		{"profile", (*Server).handleUpdateProfile, `{"name":"changed"}`},
		{"schedule", (*Server).handleDeleteSchedule, ""},
		{"webhook", (*Server).handleDeleteWebhook, ""},
		{"proxy", (*Server).handleUpdateProxyRule, `{"enabled":true}`},
		{"VM defaults", (*Server).handleUpdateVMDefaults, `{"cpus":4,"disk_gb":10,"memory_mb":2048}`},
		{"template", (*Server).handleSetVMTemplate, `{"template":false}`},
		{"provider", (*Server).handleUpdateChatConfig, `{"base_url":"https://new.example/v1","model":"other"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRegressionServer(t)
			s.cfg.Password = "test"
			s.cfg.VMGroups["original"] = "original"
			s.cfg.VMTemplates["original"] = true
			s.cfg.APITokens = []config.APIToken{{ID: "id", Name: "old"}}
			s.cfg.Profiles = []config.Profile{{ID: "id", Name: "old", Group: "original"}}
			s.cfg.Schedules = []config.Schedule{{ID: "id", Group: "original"}}
			s.cfg.Webhooks = []config.Webhook{{ID: "id", Name: "old", Secret: "xyz"}}
			s.cfg.ProxyRules = []config.ProxyRule{{ID: "id", VM: "vm1", Port: 8000}}
			s.cfg.LLM = &config.LLMConfig{BaseURL: "https://old.example/v1", APIKey: "secret"}
			s.mp = multipass.NewClientWithRunner(s.logger, func(...string) (string, error) {
				return `{"info":{"original":{"state":"Stopped"}}}`, nil
			})
			before := s.configSnapshot()
			// A pre-existing directory cannot be replaced by a config file.
			s.configPath = t.TempDir()
			r := httptest.NewRequest("PUT", "/", strings.NewReader(tc.body))
			r.SetPathValue("id", "id")
			r.SetPathValue("name", "original")
			w := httptest.NewRecorder()
			tc.handler(s, w, r)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("expected save error, got %d %s", w.Code, w.Body.String())
			}
			if !reflect.DeepEqual(s.cfg, before) {
				t.Fatal("failed save changed the live configuration")
			}
		})
	}
}

func TestGroupReferencesFollowRename(t *testing.T) {
	for _, source := range []string{"http", "chat"} {
		t.Run(source, func(t *testing.T) {
			s := newRegressionServer(t)
			s.cfg.Password = "test"
			s.cfg.VMGroups["vm1"] = "original"
			s.cfg.Profiles = []config.Profile{{ID: "p", Name: "dev", Group: "original"}}
			s.cfg.Schedules = []config.Schedule{{ID: "s", Group: "original"}}
			if source == "http" {
				r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"name":"new.group"}`))
				r.SetPathValue("name", "original")
				w := httptest.NewRecorder()
				s.handleRenameGroup(w, r)
				if w.Code != http.StatusOK {
					t.Fatal(w.Body.String())
				}
			} else {
				result, err := s.executeTool("rename_group", `{"old_name":"original","new_name":"new.group"}`)
				if err != nil || strings.Contains(result, "error") {
					t.Fatalf("%s: %v", result, err)
				}
			}
			saved, err := config.Load(s.configPath)
			if err != nil {
				t.Fatal(err)
			}
			for _, cfg := range []*config.Config{s.cfg, saved} {
				if !slices.Equal(cfg.Groups, []string{"new.group"}) || cfg.VMGroups["vm1"] != "new.group" || cfg.Profiles[0].Group != "new.group" || cfg.Schedules[0].Group != "new.group" {
					t.Fatal("a VM, profile or schedule still refers to the old group")
				}
			}
		})
	}
}

func TestGroupDeletionDetachesProfilesAndDisablesSchedules(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.Password = "test"
	s.cfg.Groups = []string{"original", "keep"}
	s.cfg.VMGroups = map[string]string{"vm1": "original", "vm2": "keep"}
	s.cfg.Profiles = []config.Profile{{ID: "one", Group: "original"}, {ID: "two", Group: "keep"}}
	s.cfg.Schedules = []config.Schedule{{ID: "one", Enabled: true, Group: "original"}, {ID: "two", Enabled: true, Group: "keep"}}

	r := httptest.NewRequest("DELETE", "/", nil)
	r.SetPathValue("name", "original")
	w := httptest.NewRecorder()
	s.handleDeleteGroup(w, r)
	if w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	saved, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []*config.Config{s.cfg, saved} {
		if !slices.Equal(cfg.Groups, []string{"keep"}) || cfg.VMGroups["vm1"] != "" || cfg.Profiles[0].Group != "" {
			t.Error("deleted group still assigned")
		}
		if cfg.Schedules[0].Enabled || cfg.Schedules[0].Group != "original" {
			t.Error("schedule should stay editable but disabled after its group is deleted")
		}
		if cfg.VMGroups["vm2"] != "keep" || cfg.Profiles[1].Group != "keep" || cfg.Schedules[1].Group != "keep" || !cfg.Schedules[1].Enabled {
			t.Error("deletion changed another group")
		}
	}
}

func TestReorderGroupsMustBePermutation(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.Groups = []string{"original", "other"}
	for _, body := range []string{`{}`, `{"groups":["original"]}`, `{"groups":["other","other"]}`, `{"groups":["original","new"]}`} {
		w := httptest.NewRecorder()
		s.handleReorderGroups(w, httptest.NewRequest("PUT", "/", strings.NewReader(body)))
		if w.Code != http.StatusBadRequest || !slices.Equal(s.cfg.Groups, []string{"original", "other"}) {
			t.Errorf("invalid order %s returned %d with groups %v", body, w.Code, s.cfg.Groups)
		}
	}
	w := httptest.NewRecorder()
	s.handleReorderGroups(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"groups":["other","original"]}`)))
	if w.Code != http.StatusOK || !slices.Equal(s.cfg.Groups, []string{"other", "original"}) {
		t.Errorf("valid reorder returned %d with groups %v", w.Code, s.cfg.Groups)
	}
}
