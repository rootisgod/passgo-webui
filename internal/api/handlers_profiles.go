package api

import (
	"net/http"

	"github.com/rootisgod/passgo-web/internal/config"
)

func (s *Server) handleListProfiles(w http.ResponseWriter, r *http.Request) {
	profiles := s.configSnapshot().GetProfiles()
	writeJSON(w, http.StatusOK, profiles)
}

func (s *Server) handleCreateProfile(w http.ResponseWriter, r *http.Request) {
	var p config.Profile
	if !readJSON(w, r, &p) {
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.AddProfile(p)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "create_profile", p.Name, "success", "")
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleUpdateProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var p config.Profile
	if !readJSON(w, r, &p) {
		return
	}
	p.ID = id

	if err := s.updateConfig(func(next *config.Config) error {
		return next.UpdateProfile(p)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "update_profile", p.Name, "success", "")
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) handleDeleteProfile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if err := s.updateConfig(func(next *config.Config) error {
		return next.DeleteProfile(id)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "delete_profile", id, "success", "")
	writeMessage(w, "profile deleted")
}
