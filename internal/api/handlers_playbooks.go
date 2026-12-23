package api

import (
	"net/http"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type playbookEntry struct {
	Name string `json:"name"`
}

func (s *Server) handleListPlaybooks(w http.ResponseWriter, r *http.Request) {
	names, err := multipass.ListPlaybooks(s.cfg.PlaybooksDir)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list playbooks")
		return
	}
	entries := make([]playbookEntry, len(names))
	for i, n := range names {
		entries[i] = playbookEntry{Name: n}
	}
	writeJSON(w, http.StatusOK, entries)
}

func (s *Server) handleGetPlaybook(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	content, err := multipass.ReadPlaybook(s.cfg.PlaybooksDir, name)
	if err != nil {
		writeError(w, http.StatusNotFound, "playbook not found")
		return
	}
	writeJSON(w, http.StatusOK, yamlDocument{Name: name, Content: content})
}

func (s *Server) handlePlaybookChange(w http.ResponseWriter, r *http.Request) {
	s.handleYAMLChange(w, r, s.playbooks())
}
