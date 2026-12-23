package api

import (
	"errors"
	"net/http"

	"github.com/rootisgod/passgo-web/internal/config"
)

// updateConfig serializes the entire read/modify/save operation. A rejected
// change must never reach readers or be persisted by a later, unrelated save.
// Keep subprocess calls, HTTP responses and event dispatch outside change.
func (s *Server) updateConfig(change func(*config.Config) error) error {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	next := s.cfg.Clone()
	if err := change(next); err != nil {
		return err
	}
	return s.commitConfigLocked(next)
}

// commitConfigLocked also serves imports, which stage files before saving.
// The pointer and startup-only fields are read without cfgMu and stay immutable.
func (s *Server) commitConfigLocked(next *config.Config) error {
	if err := next.Save(s.configPath); err != nil {
		if s.logger != nil {
			s.logger.Error("failed to save configuration", "err", err)
		}
		return errConfigSave
	}
	s.cfg.Groups, s.cfg.VMGroups, s.cfg.VMTemplates = next.Groups, next.VMGroups, next.VMTemplates
	s.cfg.VMDefaults, s.cfg.Profiles, s.cfg.Schedules = next.VMDefaults, next.Profiles, next.Schedules
	s.cfg.Webhooks, s.cfg.LLM, s.cfg.APITokens = next.Webhooks, next.LLM, next.APITokens
	s.cfg.ProfilesInitialized = next.ProfilesInitialized
	s.cfg.ProxyRules = next.ProxyRules
	return nil
}

var errConfigSave = errors.New("failed to save configuration")

// Configuration validation errors default to 400.
func writeConfigError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, errConfigSave):
		status = http.StatusInternalServerError
	case errors.Is(err, config.ErrAlreadyExists):
		status = http.StatusConflict
	case errors.Is(err, config.ErrNotFound):
		status = http.StatusNotFound
	}
	writeError(w, status, err.Error())
}
