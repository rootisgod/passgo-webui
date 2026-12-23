package api

import (
	"net/http"

	"github.com/rootisgod/passgo-web/internal/config"
)

type groupsResponse struct {
	Groups   []string          `json:"groups"`
	VMGroups map[string]string `json:"vmGroups"`
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	_, cfg, _ := s.inventory(r.Context())
	writeJSON(w, http.StatusOK, groupsResponse{Groups: cfg.Groups, VMGroups: cfg.VMGroups})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.AddGroup(req.Name)
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "create_group", req.Name, "success", "")
	writeMessage(w, "group created")
}

func (s *Server) handleRenameGroup(w http.ResponseWriter, r *http.Request) {
	oldName := r.PathValue("name")
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.RenameGroup(oldName, req.Name)
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "rename_group", req.Name, "success", "from="+oldName)
	writeMessage(w, "group renamed")
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	if err := s.updateConfig(func(next *config.Config) error {
		return next.DeleteGroup(name)
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "delete_group", name, "success", "")
	writeMessage(w, "group deleted")
}

func (s *Server) handleAssignVmGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		VM    string `json:"vm"`
		Group string `json:"group"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.VM == "" {
		writeError(w, http.StatusBadRequest, "vm is required")
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.AssignVMGroup(req.VM, req.Group)
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "assign_group", req.VM, "success", "group="+req.Group)
	writeMessage(w, "vm group updated")
}

func (s *Server) handleReorderGroups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Groups []string `json:"groups"`
	}
	if !readJSON(w, r, &req) {
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.ReorderGroups(req.Groups)
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "reorder_groups", "", "success", "")
	writeMessage(w, "groups reordered")
}
