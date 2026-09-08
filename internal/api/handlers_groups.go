package api

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
)

type groupsResponse struct {
	Groups   []string          `json:"groups"`
	VMGroups map[string]string `json:"vmGroups"`
}

func (s *Server) handleListGroups(w http.ResponseWriter, r *http.Request) {
	// Query outside the lock, but only prune if assignments stayed unchanged.
	assignments := s.configSnapshot().VMGroups
	vms, err := s.mp.WithContext(r.Context()).ListVMs()
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	if err == nil && maps.Equal(assignments, s.cfg.VMGroups) {
		vmNames := make(map[string]bool, len(vms))
		for _, vm := range vms {
			vmNames[vm.Name] = true
		}
		changed := false
		for name := range s.cfg.VMGroups {
			if !vmNames[name] {
				delete(s.cfg.VMGroups, name)
				changed = true
			}
		}
		if changed {
			s.cfg.Save(s.configPath)
		}
	}

	writeJSON(w, http.StatusOK, groupsResponse{
		Groups:   s.cfg.Groups,
		VMGroups: s.cfg.VMGroups,
	})
}

func (s *Server) handleCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	if !func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()

		if slices.Contains(s.cfg.Groups, req.Name) {
			writeError(w, http.StatusConflict, "group already exists")
			return false
		}

		s.cfg.Groups = append(s.cfg.Groups, req.Name)
		if err := s.cfg.Save(s.configPath); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save config")
			return false
		}
		return true
	}() {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	if !func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()

		idx := slices.Index(s.cfg.Groups, oldName)
		if idx < 0 {
			writeError(w, http.StatusNotFound, "group not found")
			return false
		}

		if oldName != req.Name && slices.Contains(s.cfg.Groups, req.Name) {
			writeError(w, http.StatusConflict, "group name already in use")
			return false
		}

		s.cfg.Groups[idx] = req.Name
		for vm, g := range s.cfg.VMGroups {
			if g == oldName {
				s.cfg.VMGroups[vm] = req.Name
			}
		}
		if err := s.cfg.Save(s.configPath); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save config")
			return false
		}
		return true
	}() {
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "rename_group", req.Name, "success", "from="+oldName)
	writeMessage(w, "group renamed")
}

func (s *Server) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")

	if !func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()

		idx := slices.Index(s.cfg.Groups, name)
		if idx < 0 {
			writeError(w, http.StatusNotFound, "group not found")
			return false
		}

		s.cfg.Groups = slices.Delete(s.cfg.Groups, idx, idx+1)
		for vm, g := range s.cfg.VMGroups {
			if g == name {
				delete(s.cfg.VMGroups, vm)
			}
		}
		if err := s.cfg.Save(s.configPath); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save config")
			return false
		}
		return true
	}() {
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
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.VM == "" {
		writeError(w, http.StatusBadRequest, "vm is required")
		return
	}

	if !func() bool {
		s.cfgMu.Lock()
		defer s.cfgMu.Unlock()

		if req.Group != "" && !slices.Contains(s.cfg.Groups, req.Group) {
			writeError(w, http.StatusNotFound, "group not found")
			return false
		}

		if req.Group == "" {
			delete(s.cfg.VMGroups, req.VM)
		} else {
			s.cfg.VMGroups[req.VM] = req.Group
		}
		if err := s.cfg.Save(s.configPath); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save config")
			return false
		}
		return true
	}() {
		return
	}
	s.eventLog.EmitHTTPEvent(r, "config", "assign_group", req.VM, "success", "group="+req.Group)
	writeMessage(w, "vm group updated")
}

func (s *Server) handleReorderGroups(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Groups []string `json:"groups"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request")
		return
	}

	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()

	s.cfg.Groups = req.Groups
	if err := s.cfg.Save(s.configPath); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save config")
		return
	}
	writeMessage(w, "groups reordered")
}
