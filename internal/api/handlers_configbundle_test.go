package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/internal/aiaccess"
	"github.com/rootisgod/passgo-web/internal/config"
)

func TestExportRefusesIncompleteFileLibrary(t *testing.T) {
	for _, kind := range []string{"template", "playbook"} {
		t.Run(kind, func(t *testing.T) {
			s := newRegressionServer(t)
			dir := s.cfg.CloudInitDir
			if kind == "playbook" {
				dir = s.cfg.PlaybooksDir
			}
			if err := os.WriteFile(dir, []byte("regular file in place of a directory"), 0600); err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			s.handleExportConfig(w, httptest.NewRequest(http.MethodGet, "/", nil))
			if w.Code != http.StatusInternalServerError || w.Header().Get("Content-Disposition") != "" || !strings.Contains(w.Body.String(), kind) {
				t.Fatalf("expected a clear error instead of an incomplete backup, got %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestExportConfigOmitsLLMAPIKey(t *testing.T) {
	tmp := t.TempDir()
	s := &Server{
		cfg: &config.Config{
			CloudInitDir: filepath.Join(tmp, "cloud-init"),
			PlaybooksDir: filepath.Join(tmp, "playbooks"),
			Groups:       []string{},
			VMGroups:     map[string]string{},
			VMTemplates:  map[string]bool{},
			LLM: &config.LLMConfig{
				BaseURL:  aiaccess.VercelGatewayBaseURL,
				APIKey:   "secret-key",
				Model:    aiaccess.VercelGatewayDefaultModel,
				Provider: aiaccess.ProviderVercelGateway,
			},
		},
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	rr := httptest.NewRecorder()
	s.handleExportConfig(rr, httptest.NewRequest(http.MethodGet, "/api/v1/config/export", nil))

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "secret-key") || strings.Contains(rr.Body.String(), "api_key") {
		t.Fatal("export included the LLM API key")
	}
	var bundle configBundle
	if err := json.NewDecoder(rr.Body).Decode(&bundle); err != nil {
		t.Fatalf("decode bundle: %v", err)
	}
	if bundle.Config == nil || bundle.Config.LLM == nil {
		t.Fatal("export missing LLM config")
	}
	if bundle.Config.LLM.BaseURL != aiaccess.VercelGatewayBaseURL {
		t.Fatalf("base_url = %q", bundle.Config.LLM.BaseURL)
	}
	if bundle.Config.LLM.Provider != aiaccess.ProviderVercelGateway {
		t.Fatalf("provider = %q", bundle.Config.LLM.Provider)
	}
}

func TestImportNativeProviderClearsExistingLLMAPIKey(t *testing.T) {
	tmp := t.TempDir()
	s := &Server{
		cfg: &config.Config{
			CloudInitDir: filepath.Join(tmp, "cloud-init"),
			PlaybooksDir: filepath.Join(tmp, "playbooks"),
			Groups:       []string{},
			VMGroups:     map[string]string{},
			VMTemplates:  map[string]bool{},
			LLM: &config.LLMConfig{
				BaseURL: "https://openrouter.ai/api/v1",
				APIKey:  "keep-secret",
				Model:   "anthropic/claude-sonnet-4",
			},
		},
		configPath: filepath.Join(tmp, "config.json"),
		logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	bundle := configBundle{
		Version: 1,
		Config: &configExport{
			LLM: &llmConfigExport{
				BaseURL:  "",
				Model:    "codex-default",
				ReadOnly: true,
				Provider: aiaccess.ProviderCodexCLI,
			},
		},
		CloudInitTemplates: map[string]string{},
		Playbooks:          map[string]string{},
	}
	data, err := json.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}

	rr := httptest.NewRecorder()
	s.handleImportConfig(rr, httptest.NewRequest(http.MethodPost, "/api/v1/config/import", bytes.NewReader(data)))

	if rr.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if s.cfg.LLM.APIKey != "" {
		t.Fatalf("APIKey = %q, want cleared secret", s.cfg.LLM.APIKey)
	}
	if s.cfg.LLM.Provider != aiaccess.ProviderCodexCLI || s.cfg.LLM.Model != "codex-default" || !s.cfg.LLM.ReadOnly {
		t.Fatalf("LLM config not imported correctly: %+v", s.cfg.LLM)
	}
}

func TestEmptyExportClearsStaleCollections(t *testing.T) {
	source := newRegressionServer(t)
	source.cfg.Groups = nil
	source.cfg.VMGroups = nil
	source.cfg.VMTemplates = nil
	out := httptest.NewRecorder()
	source.handleExportConfig(out, httptest.NewRequest("GET", "/", nil))
	if out.Code != http.StatusOK {
		t.Fatal(out.Body.String())
	}
	target := newRegressionServer(t)
	target.cfg.Password = "fixture"
	target.cfg.VMGroups["vm"] = "original"
	target.cfg.VMTemplates["vm"] = true
	target.cfg.Profiles = []config.Profile{{ID: "old"}}
	target.cfg.Schedules = []config.Schedule{{ID: "old"}}
	target.cfg.Webhooks = []config.Webhook{{ID: "old", Enabled: true}}
	target.cfg.ProxyRules = []config.ProxyRule{{ID: "old", VM: "vm", Port: 80}}
	in := httptest.NewRecorder()
	target.handleImportConfig(in, httptest.NewRequest("POST", "/", out.Body))
	if in.Code != http.StatusOK {
		t.Fatal(in.Body.String())
	}
	got := target.configSnapshot()
	if len(got.Groups)+len(got.VMGroups)+len(got.VMTemplates)+len(got.Schedules)+len(got.Profiles)+len(got.Webhooks)+len(got.ProxyRules) > 0 {
		t.Error("empty collections were treated as omitted on restore")
	}
	restarted, err := config.Load(target.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(restarted.Profiles) != 0 {
		t.Error("restart recreated a profile absent from the imported backup")
	}
}

func TestPartialImportPreservesUnspecifiedSettings(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.VMGroups["vm"] = "original"
	rr := httptest.NewRecorder()
	s.handleImportConfig(rr, httptest.NewRequest("POST", "/", strings.NewReader(`{"version":1,"config":{"vm_templates":{"vm":true}}}`)))
	if rr.Code != http.StatusOK || !s.cfg.VMTemplates["vm"] || s.cfg.VMGroups["vm"] != "original" {
		t.Fatalf("partial import failed: %d %s", rr.Code, rr.Body.String())
	}
}

func TestImportRejectsTrailingContentBeforeSaving(t *testing.T) {
	for _, tc := range []struct {
		name, tail string
		want       int
	}{
		{"second value", `{}`, http.StatusBadRequest},
		{"trailing garbage", `oops`, http.StatusBadRequest},
		{"oversized whitespace", strings.Repeat(" ", maxImportBodySize), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newRegressionServer(t)
			rr := httptest.NewRecorder()
			s.handleImportConfig(rr, httptest.NewRequest("POST", "/", strings.NewReader(`{"version":1,"config":{"groups":[]}}`+tc.tail)))
			if rr.Code != tc.want || len(s.cfg.Groups) != 1 {
				t.Fatalf("status %d, groups %v, want %d and original configuration", rr.Code, s.cfg.Groups, tc.want)
			}
		})
	}
}

func TestProxyCredentialsStayBoundToLocalRule(t *testing.T) {
	s := newRegressionServer(t)
	s.cfg.ProxyRules = []config.ProxyRule{{ID: "web", VM: "test", Protocol: "http", Port: 8080, Enabled: true, AccessTokenHash: strings.Repeat("a", 64), AccessTokenPrefix: "private-prefix"}}
	rr := httptest.NewRecorder()
	s.handleExportConfig(rr, httptest.NewRequest("GET", "/", nil))
	if strings.Contains(rr.Body.String(), "access_token_") {
		t.Error("backup included proxy credentials")
	}
	var b configBundle
	if err := json.Unmarshal(rr.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	rule := s.cfg.ProxyRules[0]
	b.Config.ProxyRules[0].AccessTokenHash = strings.Repeat("b", 64)
	if err := mergeBundleConfig(s.cfg, b.Config); err != nil {
		t.Fatal(err)
	}
	if s.cfg.ProxyRules[0].AccessTokenHash != rule.AccessTokenHash {
		t.Error("import changed a local token")
	}
	b.Config.ProxyRules[0].Port = 9090
	if err := mergeBundleConfig(s.cfg, b.Config); err != nil {
		t.Fatal(err)
	}
	if s.cfg.ProxyRules[0].AccessTokenHash != "" || s.cfg.ProxyRules[0].AccessTokenPrefix != "" {
		t.Error("a credential was carried to a new service")
	}
}
