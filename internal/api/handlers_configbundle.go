package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/rootisgod/passgo-web/internal/aiaccess"
	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type configBundle struct {
	Version            int               `json:"version"`
	ExportedAt         string            `json:"exported_at"`
	Config             *configExport     `json:"config"`
	CloudInitTemplates map[string]string `json:"cloud_init_templates"`
	Playbooks          map[string]string `json:"playbooks"`
}

type configExport struct {
	Groups      []string           `json:"groups"`
	VMGroups    map[string]string  `json:"vm_groups"`
	VMTemplates map[string]bool    `json:"vm_templates"`
	ProxyRules  []config.ProxyRule `json:"proxy_rules"`
	VMDefaults  *config.VMDefaults `json:"vm_defaults,omitempty"`
	LLM         *llmConfigExport   `json:"llm,omitempty"`
	Profiles    []config.Profile   `json:"profiles"`
	Schedules   []config.Schedule  `json:"schedules"`
	Webhooks    []webhookExport    `json:"webhooks"`
}

type webhookExport struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	URL        string   `json:"url"`
	Enabled    bool     `json:"enabled"`
	Categories []string `json:"categories,omitempty"`
	Results    []string `json:"results,omitempty"`
	CreatedAt  string   `json:"created_at"`
}

type llmConfigExport struct {
	BaseURL  string `json:"base_url"`
	Model    string `json:"model"`
	ReadOnly bool   `json:"read_only,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// A missing library is normal before its first save. Once a library exists,
// a read failure must not yield an apparently successful partial backup.
func exportYAML(files yamlFiles) (map[string]string, error) {
	names, err := multipass.ListYAMLFiles(files.dir)
	if err != nil {
		return nil, fmt.Errorf("read %s directory: %w", files.label, err)
	}
	docs := make(map[string]string, len(names))
	for _, name := range names {
		content, err := files.read(files.dir, name)
		if err != nil {
			return nil, fmt.Errorf("read %s %q: %w", files.label, name, err)
		}
		docs[name] = content
	}
	return docs, nil
}

func (s *Server) exportBundle() (*configBundle, error) {
	s.filesMu.RLock()
	defer s.filesMu.RUnlock()
	cfg := s.configSnapshot()
	// Empty collections mean "clear these settings". Omitted and null
	// collections in legacy or partial imports still mean "leave unchanged".
	if cfg.VMGroups == nil {
		cfg.VMGroups = map[string]string{}
	}
	if cfg.VMTemplates == nil {
		cfg.VMTemplates = map[string]bool{}
	}
	for i := range cfg.ProxyRules {
		cfg.ProxyRules[i].AccessTokenHash = ""
		cfg.ProxyRules[i].AccessTokenPrefix = ""
	}
	export := &configExport{
		Groups:      append([]string{}, cfg.Groups...),
		VMGroups:    cfg.VMGroups,
		VMTemplates: cfg.VMTemplates,
		ProxyRules:  cfg.GetProxyRules(),
		VMDefaults:  cfg.VMDefaults,
		Profiles:    cfg.GetProfiles(),
		Schedules:   cfg.GetSchedules(),
	}
	// Export webhooks without secrets
	webhooks := cfg.GetWebhooks()
	export.Webhooks = make([]webhookExport, len(webhooks))
	for i, wh := range webhooks {
		export.Webhooks[i] = webhookExport{
			ID:         wh.ID,
			Name:       wh.Name,
			URL:        wh.URL,
			Enabled:    wh.Enabled,
			Categories: wh.Categories,
			Results:    wh.Results,
			CreatedAt:  wh.CreatedAt,
		}
	}

	if cfg.LLM != nil {
		export.LLM = &llmConfigExport{
			BaseURL:  cfg.LLM.BaseURL,
			Model:    cfg.LLM.Model,
			ReadOnly: cfg.LLM.ReadOnly,
			Provider: cfg.LLM.Provider,
		}
	}
	templates, err := exportYAML(s.templates())
	if err != nil {
		return nil, err
	}
	playbooks, err := exportYAML(s.playbooks())
	if err != nil {
		return nil, err
	}

	// The picker returns absolute paths. Store the filename for bundled
	// templates so the profile also works after moving to another host.
	if base, err := filepath.Abs(cfg.CloudInitDir); err == nil {
		for i, p := range export.Profiles {
			if _, ok := templates[filepath.Base(p.CloudInit)]; ok && filepath.Dir(p.CloudInit) == base {
				export.Profiles[i].CloudInit = filepath.Base(p.CloudInit)
			}
		}
	}

	return &configBundle{
		Version:            1,
		ExportedAt:         time.Now().UTC().Format(time.RFC3339),
		Config:             export,
		CloudInitTemplates: templates,
		Playbooks:          playbooks,
	}, nil
}

func (s *Server) handleExportConfig(w http.ResponseWriter, r *http.Request) {
	bundle, err := s.exportBundle()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "export failed: "+err.Error())
		return
	}
	data, err := json.MarshalIndent(bundle, "", "  ")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "marshal config: "+err.Error())
		return
	}

	filename := fmt.Sprintf("passgo-config-%s.json", time.Now().Format("2006-01-02"))
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	w.WriteHeader(http.StatusOK)
	w.Write(data)
}

func (s *Server) handleImportConfig(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxImportBodySize)
	var bundle configBundle
	if !readJSON(w, r, &bundle) {
		return
	}
	if bundle.Version != 1 {
		writeError(w, http.StatusBadRequest, "unsupported config version")
		return
	}

	// Validate and stage the whole candidate before changing either live config or files.
	s.filesMu.Lock()
	s.cfgMu.Lock()
	err := s.importBundleLocked(bundle)
	s.cfgMu.Unlock()
	s.filesMu.Unlock()
	if err != nil {
		writeConfigError(w, fmt.Errorf("import failed: %w", err))
		return
	}
	s.reconcileTCPForwards()
	s.eventLog.EmitHTTPEvent(r, "config", "import", "", "success", "")
	writeJSON(w, http.StatusOK, map[string]any{"message": "Configuration imported", "templates_written": len(bundle.CloudInitTemplates), "playbooks_written": len(bundle.Playbooks)})
}

func (s *Server) importBundleLocked(bundle configBundle) error {
	candidate := s.cfg.Clone()
	if err := mergeBundleConfig(candidate, bundle.Config); err != nil {
		return err
	}
	files, err := stageBundleFiles(candidate, bundle)
	if err != nil {
		return err
	}
	defer files.cleanup()
	if err := files.commit(); err != nil {
		return errors.Join(err, files.rollback())
	}
	if err := s.commitConfigLocked(candidate); err != nil {
		return errors.Join(err, files.rollback())
	}
	return nil
}

func mergeBundleConfig(c *config.Config, incoming *configExport) error {
	if incoming == nil {
		return nil
	}
	if incoming.Groups != nil {
		seen := map[string]bool{}
		for _, g := range incoming.Groups {
			// Groups are display labels; preserve names accepted by create/rename.
			if g == "" {
				return fmt.Errorf("group name is required")
			}
			if seen[g] {
				return fmt.Errorf("duplicate group %q", g)
			}
			seen[g] = true
		}
		c.Groups = incoming.Groups
	}
	if incoming.VMGroups != nil {
		for vm := range incoming.VMGroups {
			if err := multipass.ValidateVMName(vm); err != nil {
				return err
			}
		}
		c.VMGroups = incoming.VMGroups
	}
	// Older profile launches stored assignments without inserting the label into
	// Groups. Reconcile the final candidate so those exports remain restorable.
	knownGroups := make(map[string]bool, len(c.Groups))
	for _, group := range c.Groups {
		knownGroups[group] = true
	}
	var missingGroups []string
	for _, group := range c.VMGroups {
		if group != "" && !knownGroups[group] {
			knownGroups[group] = true
			missingGroups = append(missingGroups, group)
		}
	}
	slices.Sort(missingGroups)
	c.Groups = append(c.Groups, missingGroups...)
	if incoming.VMTemplates != nil {
		for vm := range incoming.VMTemplates {
			if err := multipass.ValidateVMName(vm); err != nil {
				return err
			}
		}
		c.VMTemplates = incoming.VMTemplates
	}
	if incoming.ProxyRules != nil {
		old := &config.Config{ProxyRules: c.ProxyRules}
		c.ProxyRules = nil
		for _, rule := range incoming.ProxyRules {
			if err := multipass.ValidateVMName(rule.VM); err != nil {
				return err
			}
			// A backup cannot grant token access on a new service or host.
			rule.AccessTokenHash, rule.AccessTokenPrefix = "", ""
			if prev, _ := old.GetProxyRule(rule.ID); prev != nil && prev.VM == rule.VM && prev.Port == rule.Port && proxyRuleProtocol(*prev) == proxyRuleProtocol(rule) {
				rule.AccessTokenHash, rule.AccessTokenPrefix = prev.AccessTokenHash, prev.AccessTokenPrefix
			}
			if err := c.AddProxyRule(rule); err != nil {
				return err
			}
		}
	}
	if incoming.VMDefaults != nil {
		d := incoming.VMDefaults
		if d.CPUs < 1 || d.MemoryMB < 512 || d.DiskGB < 1 {
			return fmt.Errorf("invalid VM defaults")
		}
		c.VMDefaults = d
	}
	if incoming.Profiles != nil {
		c.ProfilesInitialized = true
		c.Profiles = nil
		for _, p := range incoming.Profiles {
			if err := c.AddProfile(p); err != nil {
				return err
			}
		}
	}
	if incoming.Schedules != nil {
		c.Schedules = nil
		for _, sched := range incoming.Schedules {
			if err := c.AddSchedule(sched); err != nil {
				return err
			}
		}
	}
	if incoming.Webhooks != nil {
		old := &config.Config{Webhooks: c.Webhooks}
		c.Webhooks = nil
		for _, wh := range incoming.Webhooks {
			item := config.Webhook{ID: wh.ID, Name: wh.Name, URL: wh.URL, Enabled: wh.Enabled, Categories: wh.Categories, Results: wh.Results, CreatedAt: wh.CreatedAt}
			if existing, _ := old.GetWebhook(wh.ID); existing != nil && existing.URL == wh.URL {
				item.Secret = existing.Secret
			}
			if err := c.AddWebhook(item); err != nil {
				return err
			}
		}
	}
	if incoming.LLM != nil {
		llm := incoming.LLM
		if !aiaccess.IsAllowedProvider(llm.Provider) {
			return fmt.Errorf("invalid LLM provider")
		}
		native := aiaccess.IsNativeProvider(llm.Provider)
		if !native && !isAllowedLLMBaseURL(llm.BaseURL) {
			return fmt.Errorf("invalid LLM base URL")
		}
		key := ""
		if c.LLM != nil && !native && sameCredentialEndpoint(c.LLM.BaseURL, llm.BaseURL) {
			key = c.LLM.APIKey
		}
		c.LLM = &config.LLMConfig{BaseURL: llm.BaseURL, APIKey: key, Model: llm.Model, Provider: llm.Provider, ReadOnly: llm.ReadOnly}
		if native {
			c.LLM.BaseURL = ""
		}
	}
	return nil
}
