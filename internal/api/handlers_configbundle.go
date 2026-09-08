package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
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
	Groups      []string           `json:"groups,omitempty"`
	VMGroups    map[string]string  `json:"vm_groups,omitempty"`
	VMTemplates map[string]bool    `json:"vm_templates,omitempty"`
	ProxyRules  []config.ProxyRule `json:"proxy_rules,omitempty"`
	VMDefaults  *config.VMDefaults `json:"vm_defaults,omitempty"`
	LLM         *llmConfigExport   `json:"llm,omitempty"`
	Profiles    []config.Profile   `json:"profiles,omitempty"`
	Schedules   []config.Schedule  `json:"schedules,omitempty"`
	Webhooks    []webhookExport    `json:"webhooks,omitempty"`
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

func (s *Server) handleExportConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.configSnapshot()
	export := &configExport{
		Groups:      cfg.Groups,
		VMGroups:    cfg.VMGroups,
		VMTemplates: cfg.VMTemplates,
		ProxyRules:  cfg.GetProxyRules(),
		VMDefaults:  cfg.VMDefaults,
		Profiles:    cfg.GetProfiles(),
		Schedules:   cfg.GetSchedules(),
	}
	// Export webhooks without secrets
	webhooks := cfg.GetWebhooks()
	if len(webhooks) > 0 {
		whExport := make([]webhookExport, len(webhooks))
		for i, wh := range webhooks {
			whExport[i] = webhookExport{
				ID:         wh.ID,
				Name:       wh.Name,
				URL:        wh.URL,
				Enabled:    wh.Enabled,
				Categories: wh.Categories,
				Results:    wh.Results,
				CreatedAt:  wh.CreatedAt,
			}
		}
		export.Webhooks = whExport
	}

	if cfg.LLM != nil {
		export.LLM = &llmConfigExport{
			BaseURL:  cfg.LLM.BaseURL,
			Model:    cfg.LLM.Model,
			ReadOnly: cfg.LLM.ReadOnly,
			Provider: cfg.LLM.Provider,
		}
	}
	cloudInitDir := cfg.CloudInitDir
	playbooksDir := cfg.PlaybooksDir

	// Read user cloud-init templates
	templates := make(map[string]string)
	if entries, err := os.ReadDir(cloudInitDir); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			lower := strings.ToLower(e.Name())
			if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
				continue
			}
			content, err := multipass.ReadCloudInitTemplate(cloudInitDir, e.Name())
			if err != nil {
				s.logger.Warn("export: skip cloud-init template", "name", e.Name(), "err", err)
				continue
			}
			templates[e.Name()] = content
		}
	}

	// Read playbooks
	playbooks := make(map[string]string)
	names, err := multipass.ListPlaybooks(playbooksDir)
	if err == nil {
		for _, name := range names {
			content, err := multipass.ReadPlaybook(playbooksDir, name)
			if err != nil {
				s.logger.Warn("export: skip playbook", "name", name, "err", err)
				continue
			}
			playbooks[name] = content
		}
	}

	bundle := &configBundle{
		Version:            1,
		ExportedAt:         time.Now().UTC().Format(time.RFC3339),
		Config:             export,
		CloudInitTemplates: templates,
		Playbooks:          playbooks,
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
	if err := json.NewDecoder(r.Body).Decode(&bundle); err != nil {
		writeBodyError(w, err)
		return
	}
	if bundle.Version != 1 {
		writeError(w, http.StatusBadRequest, "unsupported config version")
		return
	}

	// Validate and stage the whole candidate before changing either live config or files.
	s.cfgMu.Lock()
	err := s.importBundleLocked(bundle)
	s.cfgMu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadRequest, "import failed: "+err.Error())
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
	if err := candidate.Save(s.configPath); err != nil {
		return errors.Join(err, files.rollback())
	}
	// Startup-only fields and the cfg pointer stay immutable. Readers of mutable
	// fields always use cfgMu or configSnapshot.
	s.cfg.Groups, s.cfg.VMGroups, s.cfg.VMTemplates = candidate.Groups, candidate.VMGroups, candidate.VMTemplates
	s.cfg.ProxyRules, s.cfg.VMDefaults, s.cfg.Profiles = candidate.ProxyRules, candidate.VMDefaults, candidate.Profiles
	s.cfg.Schedules, s.cfg.Webhooks, s.cfg.LLM = candidate.Schedules, candidate.Webhooks, candidate.LLM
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
		c.ProxyRules = nil
		for _, rule := range incoming.ProxyRules {
			if err := multipass.ValidateVMName(rule.VM); err != nil {
				return err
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
			for _, vm := range sched.VMs {
				if err := multipass.ValidateVMName(vm); err != nil {
					return err
				}
			}
			if err := c.AddSchedule(sched); err != nil {
				return err
			}
		}
	}
	if incoming.Webhooks != nil {
		old := c.Clone()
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
