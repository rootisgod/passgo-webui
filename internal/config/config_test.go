package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/rootisgod/passgo-web/internal/aiaccess"
	"golang.org/x/crypto/bcrypt"
)

// --- Save / Load round-trip ---

func TestSaveLoad_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")

	orig := &Config{
		Listen:       ":9090",
		CloudInitDir: "/tmp/ci",
		Username:     "alice",
		Password:     "$2a$10$abcdefghijklmnopqrstuv", // pretend-bcrypt
		TrustProxy:   true,
		Groups:       []string{"prod", "dev"},
		VMGroups:     map[string]string{"web-01": "prod", "test-01": "dev"},
		VMTemplates:  map[string]bool{"base-image": true},
		ProxyRules: []ProxyRule{
			{ID: "px_dev", VM: "web-01", Port: 3000, Protocol: "http", Label: "dev app", Enabled: true, CreatedAt: "2026-06-15T12:00:00Z"},
			{ID: "px_ssh", VM: "web-01", Port: 22, Protocol: "ssh", HostPort: 2222, BindAddress: "0.0.0.0", Label: "ssh", Enabled: true, CreatedAt: "2026-06-15T12:01:00Z"},
		},
		LLM: &LLMConfig{
			BaseURL: "https://api.example.com",
			Model:   "gpt-4",
		},
		Profiles: []Profile{{ID: "p1", Name: "dev", CPUs: 2, MemoryMB: 2048, DiskGB: 10}},
	}
	if err := orig.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// Load fills in zero-value defaults for fields left empty — but we set
	// Listen and Username explicitly, so DeepEqual should hold on those.
	if got.Listen != orig.Listen {
		t.Errorf("Listen: got %q, want %q", got.Listen, orig.Listen)
	}
	if got.Username != orig.Username {
		t.Errorf("Username: got %q", got.Username)
	}
	if !reflect.DeepEqual(got.Groups, orig.Groups) {
		t.Errorf("Groups: got %v, want %v", got.Groups, orig.Groups)
	}
	if !reflect.DeepEqual(got.VMGroups, orig.VMGroups) {
		t.Errorf("VMGroups: got %v, want %v", got.VMGroups, orig.VMGroups)
	}
	if !reflect.DeepEqual(got.VMTemplates, orig.VMTemplates) {
		t.Errorf("VMTemplates: got %v, want %v", got.VMTemplates, orig.VMTemplates)
	}
	if !reflect.DeepEqual(got.ProxyRules, orig.ProxyRules) {
		t.Errorf("ProxyRules: got %v, want %v", got.ProxyRules, orig.ProxyRules)
	}
	wantProfiles := append([]Profile(nil), orig.Profiles...)
	wantProfiles = append(wantProfiles, agentReadyProfile)
	if !reflect.DeepEqual(got.Profiles, wantProfiles) {
		t.Errorf("Profiles: got %+v, want %+v", got.Profiles, wantProfiles)
	}
	if got.LLM == nil || got.LLM.Model != "gpt-4" {
		t.Errorf("LLM: got %+v", got.LLM)
	}
	if !got.TrustProxy {
		t.Error("TrustProxy lost in round-trip")
	}
}

// --- Atomic save behavior ---

func TestSave_NoStrayTmpFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "c.json")
	c := &Config{Listen: ":8080", Username: "u", Password: "p"}
	if err := c.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		// After a successful save, only c.json should be present — no .config-*.tmp leftovers.
		if e.Name() != "c.json" && strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("stray tmp file after save: %s", e.Name())
		}
	}
}

func TestSave_OverwritesAtomically(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	v1 := &Config{Listen: ":1", Username: "v1user", Password: "x"}
	v2 := &Config{Listen: ":2", Username: "v2user", Password: "x"}

	if err := v1.Save(path); err != nil {
		t.Fatal(err)
	}
	if err := v2.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Username != "v2user" {
		t.Errorf("v2 not persisted: got %q", got.Username)
	}
}

func TestSave_InvalidParentReturnsError(t *testing.T) {
	// A regular file cannot be a parent directory on any supported platform.
	parent := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(parent, nil, 0600); err != nil {
		t.Fatal(err)
	}
	c := &Config{Listen: ":8080", Username: "u", Password: "p"}
	err := c.Save(filepath.Join(parent, "subdir", "c.json"))
	if err == nil {
		t.Error("expected save error on invalid path")
	}
}

// --- Load defaults ---

func TestLoad_MissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.json"))
	if err == nil {
		t.Error("expected error for missing file")
	}
}

func TestLoad_FillsDefaults(t *testing.T) {
	// Write a minimal config and verify defaults are filled on Load.
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{"password":"test-password"}`), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if c.Listen != "127.0.0.1:8080" {
		t.Errorf("Listen default: got %q", c.Listen)
	}
	if c.Username != "admin" {
		t.Errorf("Username default: got %q", c.Username)
	}
	if c.Password != "test-password" {
		t.Errorf("Password default: got %q", c.Password)
	}
	if c.Groups == nil {
		t.Error("Groups should default to empty slice, not nil")
	}
	if c.VMGroups == nil {
		t.Error("VMGroups should default to empty map, not nil")
	}
	if c.VMTemplates == nil {
		t.Error("VMTemplates should default to empty map, not nil")
	}
	if c.ProxyRules == nil {
		t.Error("ProxyRules should default to empty slice, not nil")
	}
	if p, _ := c.GetProfile("agent-ready"); p == nil {
		t.Error("agent-ready profile should be available by default")
	}
	if c.LLM == nil || c.LLM.BaseURL != aiaccess.VercelGatewayBaseURL || c.LLM.Model != aiaccess.VercelGatewayDefaultModel || c.LLM.Provider != aiaccess.ProviderVercelGateway {
		t.Errorf("LLM default = %+v", c.LLM)
	}
}

func TestLoad_MalformedJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(path, []byte(`{not json`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Error("expected parse error")
	}
}

// --- Password / bcrypt ---

func TestHashPassword_VerifiesWithBcrypt(t *testing.T) {
	hash, err := HashPassword("s3cret")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("s3cret")); err != nil {
		t.Errorf("bcrypt compare: %v", err)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(hash), []byte("wrong")); err == nil {
		t.Error("wrong password should not match")
	}
}

func TestMigratePassword_PlaintextGetsHashed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	cfg := &Config{Listen: ":8080", Username: "u", Password: "plain-text"}
	if err := cfg.Save(path); err != nil {
		t.Fatal(err)
	}

	migrated, err := MigratePassword(cfg, path)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if !migrated {
		t.Fatal("expected migrated=true")
	}
	if !strings.HasPrefix(cfg.Password, "$2") {
		t.Errorf("password not bcrypt-hashed: %q", cfg.Password)
	}
	// The old plaintext must still authenticate via bcrypt.
	if err := bcrypt.CompareHashAndPassword([]byte(cfg.Password), []byte("plain-text")); err != nil {
		t.Errorf("migrated hash does not match original password: %v", err)
	}
	// File on disk should also have the hashed version.
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Password != cfg.Password {
		t.Error("migrated password not persisted to disk")
	}
}

func TestMigratePassword_AlreadyHashedNoOp(t *testing.T) {
	already, _ := HashPassword("existing")
	cfg := &Config{Password: already}
	migrated, err := MigratePassword(cfg, filepath.Join(t.TempDir(), "c.json"))
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if migrated {
		t.Error("expected migrated=false for already-hashed password")
	}
	if cfg.Password != already {
		t.Error("hash should be unchanged")
	}
}

// --- Profile CRUD ---

func TestStarterProfileIsSeededOnlyOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	// Older configurations may already have unrelated custom profiles.
	old := &Config{Password: "fixture", Profiles: []Profile{{ID: "mine", Name: "My profile"}}}
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteProfile(agentReadyProfile.ID); err != nil {
		t.Fatalf("first upgrade should add the starter profile: %v", err)
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	restarted, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restarted.Profiles, old.Profiles) {
		t.Errorf("restart restored a deleted profile: %v", restarted.Profiles)
	}
}

func TestProfileCRUD(t *testing.T) {
	c := &Config{}
	p := Profile{ID: "dev", Name: "Dev", CPUs: 2, MemoryMB: 2048, DiskGB: 10}

	if err := c.AddProfile(p); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := c.AddProfile(p); err == nil {
		t.Error("duplicate ID should error")
	}

	got, idx := c.GetProfile("dev")
	if idx != 0 || got == nil || got.Name != "Dev" {
		t.Errorf("get: idx=%d got=%+v", idx, got)
	}

	p.Name = "DevUpdated"
	if err := c.UpdateProfile(p); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = c.GetProfile("dev")
	if got.Name != "DevUpdated" {
		t.Errorf("after update: %q", got.Name)
	}

	if err := c.UpdateProfile(Profile{ID: "nope", Name: "x"}); err == nil {
		t.Error("update non-existent should error")
	}

	if err := c.DeleteProfile("dev"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, idx := c.GetProfile("dev"); idx != -1 {
		t.Error("still present after delete")
	}
	if err := c.DeleteProfile("dev"); err == nil {
		t.Error("delete non-existent should error")
	}
}

func TestProfileAndScheduleInputsMatchLaunchAndPlaybookRules(t *testing.T) {
	for _, name := range []string{"setup.prod.YML", "deploy.yaml", "helpers_v2.yml"} {
		p := Profile{ID: "p", Name: "Profile", Release: "24.04", Playbook: name}
		s := Schedule{ID: "s", Name: "Schedule", Action: "playbook", Time: "09:00", Days: []int{1}, VMs: []string{"vm-1"}, Playbook: name}
		if p.Validate() != nil || s.Validate() != nil {
			t.Errorf("valid stored name %q rejected", name)
		}
	}
	for _, name := range []string{"../other.yml", "file.txt", "a/b.yml"} {
		p := Profile{ID: "p", Name: "Profile", Playbook: name}
		s := Schedule{ID: "s", Name: "Schedule", Action: "playbook", Time: "09:00", Days: []int{1}, VMs: []string{"vm-1"}, Playbook: name}
		if p.Validate() == nil || s.Validate() == nil {
			t.Errorf("invalid playbook name %q accepted", name)
		}
	}
	for _, p := range []Profile{{ID: "p", Name: "Profile", Release: "-v"}, {ID: "p", Name: "Profile", Network: "--bad"}} {
		if p.Validate() == nil {
			t.Error("invalid launch option accepted")
		}
	}
	if err := (&Schedule{ID: "s", Name: "Schedule", Action: "start", Time: "09:00", Days: []int{1}, VMs: []string{"bad name"}}).Validate(); err == nil {
		t.Error("invalid scheduled VM accepted")
	}
}

func TestProfileValidate(t *testing.T) {
	if err := (&Profile{}).Validate(); err == nil {
		t.Error("empty profile should fail validation")
	}
	if err := (&Profile{ID: "bad id!", Name: "x"}).Validate(); err == nil {
		t.Error("invalid ID chars should fail")
	}
	if err := (&Profile{ID: "ok", Name: "x", MemoryMB: 100}).Validate(); err == nil {
		t.Error("memory below 512 should fail")
	}
	if err := (&Profile{ID: "ok", Name: "x", MemoryMB: 0, CPUs: 0, DiskGB: 0}).Validate(); err != nil {
		t.Errorf("zero memory/cpu/disk (use defaults) should be valid: %v", err)
	}
}

// --- Schedule CRUD ---

func TestScheduleCRUD(t *testing.T) {
	c := &Config{}
	s := Schedule{
		ID: "morning", Name: "Morning start", Enabled: true,
		Action: "start", Time: "09:00", Days: []int{1, 2, 3, 4, 5},
		Group: "prod",
	}
	if err := c.AddSchedule(s); err != nil {
		t.Fatalf("add: %v", err)
	}
	got, _ := c.GetSchedule("morning")
	if got == nil || got.Time != "09:00" {
		t.Errorf("get: %+v", got)
	}

	s.Time = "08:00"
	if err := c.UpdateSchedule(s); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = c.GetSchedule("morning")
	if got.Time != "08:00" {
		t.Errorf("after update: %q", got.Time)
	}

	if err := c.DeleteSchedule("morning"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, idx := c.GetSchedule("morning"); idx != -1 {
		t.Error("still present after delete")
	}
}

func TestScheduleValidate(t *testing.T) {
	cases := []struct {
		name string
		s    Schedule
		ok   bool
	}{
		{"valid", Schedule{ID: "a", Name: "n", Action: "start", Time: "08:00", Days: []int{1}, Group: "g"}, true},
		{"empty id", Schedule{Name: "n", Action: "start", Time: "08:00", Days: []int{1}, Group: "g"}, false},
		{"bad action", Schedule{ID: "a", Name: "n", Action: "zap", Time: "08:00", Days: []int{1}, Group: "g"}, false},
		{"bad time", Schedule{ID: "a", Name: "n", Action: "start", Time: "25:00", Days: []int{1}, Group: "g"}, false},
		{"no days", Schedule{ID: "a", Name: "n", Action: "start", Time: "08:00", Group: "g"}, false},
		{"playbook action no playbook", Schedule{ID: "a", Name: "n", Action: "playbook", Time: "08:00", Days: []int{1}, Group: "g"}, false},
		{"no vms or group", Schedule{ID: "a", Name: "n", Action: "start", Time: "08:00", Days: []int{1}}, false},
	}
	for _, tc := range cases {
		err := tc.s.Validate()
		if tc.ok && err != nil {
			t.Errorf("%s: expected ok, got %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

// --- Webhook CRUD ---

func TestWebhookCRUD(t *testing.T) {
	c := &Config{}
	w := Webhook{ID: "w1", Name: "slack", URL: "https://hooks.example.com/x", Enabled: true}
	if err := c.AddWebhook(w); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got, _ := c.GetWebhook("w1"); got == nil {
		t.Fatal("not found after add")
	}
	w.Enabled = false
	if err := c.UpdateWebhook(w); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ := c.GetWebhook("w1")
	if got.Enabled {
		t.Error("update didn't take")
	}
	if err := c.DeleteWebhook("w1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.DeleteWebhook("w1"); err == nil {
		t.Error("delete non-existent should error")
	}
}

func TestWebhookValidate(t *testing.T) {
	bad := []Webhook{
		{Name: "", URL: "https://ok"},
		{Name: "x", URL: ""},
		{Name: "x", URL: "ftp://nope"},
		{Name: "x", URL: "https://ok", Categories: []string{"made-up"}},
		{Name: "x", URL: "https://ok", Results: []string{"weird"}},
	}
	for _, w := range bad {
		if err := w.Validate(); err == nil {
			t.Errorf("expected validation error for %+v", w)
		}
	}

	good := Webhook{Name: "x", URL: "https://ok", Categories: []string{"vm", "schedule"}, Results: []string{"success", "failed"}}
	if err := good.Validate(); err != nil {
		t.Errorf("valid webhook rejected: %v", err)
	}
}

// --- APIToken CRUD ---

func TestAPITokenCRUD(t *testing.T) {
	c := &Config{}
	tok := APIToken{ID: "t1", Name: "ci", Prefix: "pgo_abc", Hash: "hash1", CreatedAt: "2026-04-16"}
	if err := c.AddAPIToken(tok); err != nil {
		t.Fatalf("add: %v", err)
	}
	if got, _ := c.GetAPIToken("t1"); got == nil || got.Hash != "hash1" {
		t.Errorf("get: %+v", got)
	}
	if err := c.DeleteAPIToken("t1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.DeleteAPIToken("t1"); err == nil {
		t.Error("delete non-existent should error")
	}
}

// --- ProxyRule CRUD ---

func TestProxyRuleCRUD(t *testing.T) {
	c := &Config{}
	rule := ProxyRule{ID: "px_dev", VM: "dev-vm", Port: 5173, Label: "vite", Enabled: true, CreatedAt: "2026-06-15T12:00:00Z"}
	if err := c.AddProxyRule(rule); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := c.AddProxyRule(rule); err == nil {
		t.Error("duplicate ID should error")
	}
	dupeTarget := ProxyRule{ID: "px_other", VM: "dev-vm", Port: 5173, Enabled: true, CreatedAt: "2026-06-15T12:01:00Z"}
	if err := c.AddProxyRule(dupeTarget); err == nil {
		t.Error("duplicate VM/port should error")
	}
	sshRule := ProxyRule{ID: "px_ssh", VM: "dev-vm", Port: 22, Protocol: "ssh", HostPort: 2222, Enabled: true, CreatedAt: "2026-06-15T12:02:00Z"}
	if err := c.AddProxyRule(sshRule); err != nil {
		t.Fatalf("add ssh rule: %v", err)
	}
	dupeHostPort := ProxyRule{ID: "px_ssh_other", VM: "other-vm", Port: 22, Protocol: "ssh", HostPort: 2222, Enabled: true, CreatedAt: "2026-06-15T12:03:00Z"}
	if err := c.AddProxyRule(dupeHostPort); err == nil {
		t.Error("duplicate SSH host port should error")
	}
	got, idx := c.GetProxyRule("px_dev")
	if idx != 0 || got == nil || got.Port != 5173 {
		t.Errorf("get: idx=%d got=%+v", idx, got)
	}
	rule.Enabled = false
	if err := c.UpdateProxyRule(rule); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, _ = c.GetProxyRule("px_dev")
	if got.Enabled {
		t.Error("update didn't take")
	}
	if err := c.DeleteProxyRule("px_dev"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := c.DeleteProxyRule("px_dev"); err == nil {
		t.Error("delete non-existent should error")
	}
}

func TestProxyRuleValidate(t *testing.T) {
	cases := []struct {
		name string
		rule ProxyRule
		ok   bool
	}{
		{"valid", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 3000, Enabled: true, CreatedAt: "2026-06-15T12:00:00Z"}, true},
		{"valid ssh", ProxyRule{ID: "px_ssh", VM: "dev-vm", Port: 22, Protocol: "ssh", HostPort: 2222, Enabled: true, CreatedAt: "2026-06-15T12:00:00Z"}, true},
		{"valid token hash", ProxyRule{ID: "px_token", VM: "dev-vm", Port: 3000, Protocol: "http", AccessTokenHash: strings.Repeat("a", 64), Enabled: true, CreatedAt: "2026-06-15T12:00:00Z"}, true},
		{"empty id", ProxyRule{VM: "dev-vm", Port: 3000}, false},
		{"bad id", ProxyRule{ID: "bad id", VM: "dev-vm", Port: 3000}, false},
		{"empty vm", ProxyRule{ID: "px_ok", Port: 3000}, false},
		{"bad port", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 0}, false},
		{"bad protocol", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 3000, Protocol: "smtp"}, false},
		{"ssh missing host port", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 22, Protocol: "ssh"}, false},
		{"ssh bad bind", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 22, Protocol: "ssh", HostPort: 2222, BindAddress: "example.com"}, false},
		{"http host port", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 3000, Protocol: "http", HostPort: 2222}, false},
		{"bad token hash", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 3000, Protocol: "http", AccessTokenHash: "secret"}, false},
		{"bad expiry", ProxyRule{ID: "px_ok", VM: "dev-vm", Port: 3000, ExpiresAt: "tomorrow"}, false},
	}
	for _, tc := range cases {
		err := tc.rule.Validate()
		if tc.ok && err != nil {
			t.Errorf("%s: expected ok, got %v", tc.name, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}
}

// --- CreateDefault ---

func TestLoginOverridesAreProcessLocal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	c, err := CreateDefaultForUser(path, "owner", "original-password")
	if err != nil {
		t.Fatal(err)
	}
	if !c.CheckCredentials("owner", "original-password") {
		t.Fatal("new config ignored initial username")
	}
	if err := c.SetLoginOverride("temporary", "one-run-only"); err != nil {
		t.Fatal(err)
	}
	if c.CheckCredentials("owner", "original-password") || c.CheckCredentials("temporary", "original-password") || !c.CheckCredentials("temporary", "one-run-only") {
		t.Fatal("login did not use the overrides")
	}
	next := c.Clone()
	next.Groups = []string{"persisted"}
	if err := next.Save(path); err != nil {
		t.Fatal(err)
	}
	reloaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.CheckCredentials("owner", "original-password") || reloaded.CheckCredentials("temporary", "one-run-only") || len(reloaded.Groups) != 1 {
		t.Fatal("unrelated save persisted login overrides or lost the group")
	}
	if err := c.SetLoginOverride("session-user", ""); err != nil || !c.CheckCredentials("session-user", "original-password") {
		t.Fatal("username-only override lost the saved password")
	}
}

func TestCreateDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	cfg, err := CreateDefault(path, "test-password")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if cfg.Username != "admin" {
		t.Errorf("username: %q", cfg.Username)
	}
	// Default password must be bcrypt-hashed, not literal "admin".
	if !strings.HasPrefix(cfg.Password, "$2") {
		t.Errorf("expected bcrypt password, got %q", cfg.Password)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(cfg.Password), []byte("test-password")); err != nil {
		t.Errorf("default password doesn't verify: %v", err)
	}
	if cfg.VMTemplates == nil {
		t.Error("VMTemplates should be initialized")
	}
	if cfg.ProxyRules == nil {
		t.Error("ProxyRules should be initialized")
	}
	if cfg.LLM == nil || cfg.LLM.BaseURL != aiaccess.VercelGatewayBaseURL || cfg.LLM.Model != aiaccess.VercelGatewayDefaultModel || cfg.LLM.Provider != aiaccess.ProviderVercelGateway {
		t.Errorf("LLM default = %+v", cfg.LLM)
	}

	// The file should exist on disk.
	if _, err := os.Stat(path); err != nil {
		t.Errorf("file not created: %v", err)
	}
}

func TestFreshAndReloadedDefaultsAgree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	fresh, err := CreateDefault(path, "initial-private-password")
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.PlaybooksDir == "" || fresh.PlaybooksDir != loaded.PlaybooksDir || fresh.VMDefaults == nil || *fresh.VMDefaults != *loaded.VMDefaults {
		t.Fatal("first boot defaults differ")
	}
}

func TestMissingPasswordFailsClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{}`), 0600)
	if _, err := Load(path); err == nil {
		t.Fatal("missing password accepted")
	}
}

func TestPersistedResourceDefaults(t *testing.T) {
	c := &Config{VMDefaults: &VMDefaults{CPUs: 8, MemoryMB: 8192, DiskGB: 100}}
	cpu, ram, disk := c.ResolveVMResources(0, 2048, 0)
	if cpu != 8 || ram != 2048 || disk != 100 {
		t.Fatalf("resources=%d %d %d", cpu, ram, disk)
	}
}
