package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type ansibleRunRequest struct {
	Playbook string   `json:"playbook"`
	VMs      []string `json:"vms"`
	Groups   []string `json:"groups,omitempty"`
}

type ansibleStatusResponse struct {
	Installed    bool   `json:"installed"`
	Version      string `json:"version,omitempty"`
	Error        string `json:"error,omitempty"`
	PlaybooksDir string `json:"playbooks_dir"`
	SSHKeyPath   string `json:"ssh_key_path,omitempty"`
}

type ansibleOutputEvent struct {
	Type     string `json:"type"`
	Content  string `json:"content"`
	ExitCode *int   `json:"exit_code,omitempty"`
}

type ansibleRunStatusResponse struct {
	ID       string   `json:"id,omitempty"`
	Active   bool     `json:"active"`
	Playbook string   `json:"playbook,omitempty"`
	VMs      []string `json:"vms,omitempty"`
	Status   string   `json:"status,omitempty"`
	ExitCode *int     `json:"exit_code,omitempty"`
}

func (s *Server) handleAnsibleStatus(w http.ResponseWriter, r *http.Request) {
	defaults := s.configSnapshot().VMDefaults
	path, err := exec.LookPath("ansible-playbook")
	if err != nil {
		writeJSON(w, http.StatusOK, ansibleStatusResponse{
			Installed:    false,
			Error:        "ansible-playbook not found in PATH",
			PlaybooksDir: s.cfg.PlaybooksDir,
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, path, "--version").Output()
	version := ""
	if err == nil {
		lines := strings.SplitN(string(out), "\n", 2)
		if len(lines) > 0 {
			version = strings.TrimSpace(lines[0])
		}
	}

	// Resolve effective SSH key path
	sshKeyPath := ""
	if defaults != nil {
		sshKeyPath = defaults.SSHPrivateKey
	}
	if sshKeyPath == "" {
		sshKeyPath = multipass.FindMultipassSSHKey()
	}

	writeJSON(w, http.StatusOK, ansibleStatusResponse{
		Installed:    true,
		Version:      version,
		PlaybooksDir: s.cfg.PlaybooksDir,
		SSHKeyPath:   sshKeyPath,
	})
}

// handleRunPlaybook starts a playbook run. The process runs in the background
// and survives client disconnects. Use GET /ansible/run/output to stream output.
func (s *Server) handleRunPlaybook(w http.ResponseWriter, r *http.Request) {
	var req ansibleRunRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Playbook == "" {
		writeError(w, http.StatusBadRequest, "playbook is required")
		return
	}
	if len(req.VMs) == 0 && len(req.Groups) == 0 {
		writeError(w, http.StatusBadRequest, "at least one VM or group must be selected")
		return
	}

	// Resolve and deduplicate first. An empty inventory filter means "all"
	// only for inventory downloads, never for a submitted playbook.
	cfg := s.configSnapshot()
	targetVMs := slices.Clone(req.VMs)
	for vm, group := range cfg.VMGroups {
		if group != "" && slices.Contains(req.Groups, group) {
			targetVMs = append(targetVMs, vm)
		}
	}
	slices.Sort(targetVMs)
	targetVMs = slices.Compact(targetVMs)
	if len(targetVMs) == 0 {
		writeError(w, http.StatusBadRequest, "the selected groups contain no VMs")
		return
	}

	// ReadPlaybook applies the same filename contract as create/import/edit.
	if _, err := multipass.ReadPlaybook(cfg.PlaybooksDir, req.Playbook); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, vm := range targetVMs {
		if cfg.VMTemplates[vm] {
			writeError(w, http.StatusConflict, s.templateProtectedError("running playbooks on"))
			return
		}
		if err := multipass.ValidateVMName(vm); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	job := queueEntry{Playbook: req.Playbook, VMs: targetVMs, actor: "user"}
	id, ok := s.ansibleRunner.submit(job, false)
	if !ok {
		writeError(w, http.StatusConflict, "a playbook is already running or the server is shutting down")
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{"id": id, "status": "started", "playbook": req.Playbook})
}

// handleAnsibleRunOutput streams output from the current run via SSE.
// Replays buffered output first, then streams new lines as they arrive.
func (s *Server) handleAnsibleRunOutput(w http.ResponseWriter, r *http.Request) {
	run := s.ansibleRunner.getCurrent()
	if run == nil {
		writeError(w, http.StatusNotFound, "no ansible run")
		return
	}

	if id := r.URL.Query().Get("id"); id != "" && id != run.ID {
		writeError(w, http.StatusConflict, "a different playbook run is now active")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher.Flush()
	offset := 0
	for {
		lines, next, updated, exitCode := run.readOutput(offset)
		for _, line := range lines {
			if err := sendSSEEvent(w, flusher, ansibleOutputEvent{Type: "output", Content: line}); err != nil {
				return
			}
		}
		if updated == nil {
			_ = sendSSEEvent(w, flusher, ansibleOutputEvent{Type: "done", ExitCode: &exitCode})
			return
		}
		offset = next
		select {
		case <-r.Context().Done():
			return
		case <-updated:
		}
	}
}

// handleAnsibleRunStatus returns the current run state without streaming.
func (s *Server) handleAnsibleRunStatus(w http.ResponseWriter, r *http.Request) {
	run := s.ansibleRunner.getCurrent()
	if run == nil {
		writeJSON(w, http.StatusOK, ansibleRunStatusResponse{Active: false})
		return
	}
	run.mu.Lock()
	resp := ansibleRunStatusResponse{
		ID:       run.ID,
		Active:   true,
		Playbook: run.Playbook,
		VMs:      run.VMs,
		Status:   run.Status,
	}
	if run.Status != "running" {
		code := run.ExitCode
		resp.ExitCode = &code
	}
	run.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

// handleCancelAnsibleRun cancels the current running playbook.
func (s *Server) handleCancelAnsibleRun(w http.ResponseWriter, r *http.Request) {
	if s.ansibleRunner.cancel(r.URL.Query().Get("id")) {
		writeMessage(w, "run cancelled")
	} else {
		writeError(w, http.StatusNotFound, "no running playbook to cancel")
	}
}

// handleClearAnsibleRun clears the completed run so a new one can start.
func (s *Server) handleClearAnsibleRun(w http.ResponseWriter, r *http.Request) {
	if !s.ansibleRunner.clear(r.URL.Query().Get("id")) {
		writeError(w, http.StatusConflict, "the run is still active or no longer current")
		return
	}
	writeMessage(w, "run cleared")
}

// handleAnsibleRunQueue returns the current queue of pending ansible runs.
func (s *Server) handleAnsibleRunQueue(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.ansibleRunner.getQueue())
}

// handleClearAnsibleRunQueue removes all pending queue entries.
func (s *Server) handleClearAnsibleRunQueue(w http.ResponseWriter, r *http.Request) {
	s.ansibleRunner.clearQueue()
	writeMessage(w, "queue cleared")
}

// preparePlaybookRun builds the command for either manual or queued jobs.
func (s *Server) preparePlaybookRun(ctx context.Context, playbook string, vms []string) (*exec.Cmd, string, error) {
	if len(vms) == 0 {
		return nil, "", fmt.Errorf("a playbook run requires at least one target VM")
	}
	cfg := s.configSnapshot()
	ansiblePath, err := exec.LookPath("ansible-playbook")
	if err != nil {
		return nil, "", err
	}
	if _, err := multipass.ReadPlaybook(cfg.PlaybooksDir, playbook); err != nil {
		return nil, "", err
	}
	key := ""
	if cfg.VMDefaults != nil {
		key = cfg.VMDefaults.SSHPrivateKey
	}
	if key == "" {
		key = multipass.FindMultipassSSHKey()
	}
	inventory, err := s.generateInventoryYAMLContext(ctx, vms, "ubuntu", key)
	if err != nil {
		return nil, "", err
	}
	tmp, err := os.CreateTemp("", "passgo-ansible-inventory-*.yml")
	if err != nil {
		return nil, "", err
	}
	if _, err := tmp.WriteString(inventory); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, "", err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return nil, "", err
	}
	cmd := exec.CommandContext(ctx, ansiblePath, "-i", tmp.Name(), filepath.Join(cfg.PlaybooksDir, playbook))
	cmd.Env = append(os.Environ(), "ANSIBLE_FORCE_COLOR=true", "ANSIBLE_HOST_KEY_CHECKING=False")
	return cmd, tmp.Name(), nil
}

func sendSSEEvent(w http.ResponseWriter, flusher http.Flusher, event ansibleOutputEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
