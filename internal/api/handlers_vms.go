package api

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func (s *Server) handleListVMs(w http.ResponseWriter, r *http.Request) {
	vms, err := s.mp.WithContext(r.Context()).ListVMs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, vms)
}

func (s *Server) handleGetVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	vm, err := s.mp.GetVMInfo(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

type createVMRequest struct {
	Name      string  `json:"name"`
	Release   string  `json:"release"`
	CPUs      int     `json:"cpus"`
	MemoryMB  int     `json:"memoryMB"`
	DiskGB    int     `json:"diskGB"`
	CloudInit *string `json:"cloudInit"`
	Network   *string `json:"network"`
	Profile   string  `json:"profile"`
	Playbook  *string `json:"playbook"`

	// The published Postman examples use the same spelling as profiles.
	MemoryAlias    int     `json:"memory_mb"`
	DiskAlias      int     `json:"disk_gb"`
	CloudInitAlias *string `json:"cloud_init"`
}

// resolve uses one consistent snapshot. Omitted options inherit the profile,
// while an explicit empty string clears a template, network or playbook.
func (req createVMRequest) resolve(cfg *config.Config) (config.Profile, error) {
	var opts config.Profile
	if req.Profile != "" {
		p, _ := cfg.GetProfile(req.Profile)
		if p == nil {
			return opts, fmt.Errorf("profile not found: %s", req.Profile)
		}
		opts = *p
	}
	if req.MemoryMB != 0 && req.MemoryAlias != 0 && req.MemoryMB != req.MemoryAlias ||
		req.DiskGB != 0 && req.DiskAlias != 0 && req.DiskGB != req.DiskAlias ||
		req.CloudInit != nil && req.CloudInitAlias != nil && *req.CloudInit != *req.CloudInitAlias {
		return opts, fmt.Errorf("conflicting values for launch options")
	}
	opts.Release = cmp.Or(req.Release, opts.Release)
	opts.CPUs, opts.MemoryMB, opts.DiskGB = cfg.ResolveVMResources(
		cmp.Or(req.CPUs, opts.CPUs),
		cmp.Or(req.MemoryMB, req.MemoryAlias, opts.MemoryMB),
		cmp.Or(req.DiskGB, req.DiskAlias, opts.DiskGB),
	)
	if opts.CPUs < multipass.MinCPUCores || opts.MemoryMB < multipass.MinRAMMB || opts.DiskGB < multipass.MinDiskGB {
		return opts, fmt.Errorf("a VM requires at least %d CPU, %d MB of memory and %d GB of disk", multipass.MinCPUCores, multipass.MinRAMMB, multipass.MinDiskGB)
	}
	if template := cmp.Or(req.CloudInit, req.CloudInitAlias); template != nil {
		opts.CloudInit = *template
	}
	if req.Network != nil {
		opts.Network = *req.Network
	}
	if req.Playbook != nil {
		opts.Playbook = *req.Playbook
	}
	if opts.Playbook != "" {
		if err := multipass.ValidatePlaybookFilename(opts.Playbook); err != nil {
			return opts, err
		}
	}
	if err := multipass.ValidateLaunchOptions(opts.Release, opts.Network); err != nil {
		return opts, err
	}
	return opts, nil
}

func (s *Server) handleCreateVM(w http.ResponseWriter, r *http.Request) {
	var req createVMRequest
	if !readJSON(w, r, &req) {
		return
	}
	cfg := s.configSnapshot()
	opts, err := req.resolve(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	name := multipass.ResolveLaunchName(req.Name)
	if err := multipass.ValidateVMName(name); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	done, err := s.createVM(context.Background(), name, opts, "user")
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if done == nil {
		writeError(w, http.StatusConflict, launchConflict)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"name": name, "message": "VM launch started"})
}

const launchConflict = "a launch is already in progress for this name or the server is shutting down"

func (s *Server) createVM(ctx context.Context, name string, opts config.Profile, actor string) (<-chan error, error) {
	content, err := s.launchTemplate(opts.CloudInit)
	if err != nil {
		return nil, err
	}
	launch := multipass.LaunchOptions{Name: name, Release: opts.Release, CPUs: opts.CPUs, MemoryMB: opts.MemoryMB, DiskGB: opts.DiskGB, Network: opts.Network, CloudInit: content}
	job := launchJob{name: name, action: "create", actor: actor}
	return s.startLaunch(ctx, job, func(mp *multipass.Client) error {
		if _, err := mp.Launch(launch); err != nil {
			return err
		}
		if opts.Group != "" {
			if err := s.assignProfileGroup(name, opts.ID); err != nil {
				s.eventLog.EmitEvent("config", "assign_group", "system", name, "failed", err.Error())
				s.logger.Error("failed to assign profile group", "vm", name, "profile", opts.ID, "err", err)
			}
		}
		if opts.Playbook != "" {
			s.ansibleRunner.enqueue(opts.Playbook, []string{name}, actor)
		}
		return nil
	}), nil
}

// Profiles can reference a filename, built-in identifier or a path returned
// by the template picker. Resolve only offered templates, never arbitrary
// server files supplied by a request.
func (s *Server) launchTemplate(ref string) ([]byte, error) {
	if ref == "" {
		return nil, nil
	}
	if name, ok := strings.CutPrefix(ref, "builtin:"); ok {
		content, err := s.builtinTemplatesFS.ReadFile("cloud-init/" + name)
		if err != nil {
			return nil, fmt.Errorf("built-in template not found: %s", name)
		}
		return content, nil
	}
	templates, err := s.mp.GetAllCloudInitTemplates([]string{s.cfg.CloudInitDir})
	if err != nil {
		return nil, err
	}
	for _, t := range templates {
		if ref == t.Label || filepath.Clean(ref) == t.Path {
			return multipass.ReadLaunchTemplate(t.Path)
		}
	}
	return nil, fmt.Errorf("cloud-init template not found: %s", ref)
}

// Built-in and imported profiles can name a group before it exists.
// Re-read the profile after launch in case its group was renamed or removed.
func (s *Server) assignProfileGroup(vm, profileID string) error {
	return s.updateConfig(func(next *config.Config) error {
		profile, _ := next.GetProfile(profileID)
		if profile == nil || profile.Group == "" {
			return nil
		}
		group := profile.Group
		if !slices.Contains(next.Groups, group) {
			if err := next.AddGroup(group); err != nil {
				return err
			}
		}
		return next.AssignVMGroup(vm, group)
	})
}

type cloneVMRequest struct {
	Name     string `json:"name"`
	Snapshot string `json:"snapshot"`
}

func (s *Server) handleCloneVM(w http.ResponseWriter, r *http.Request) {
	source, ok := validVMName(w, r, "name")
	if !ok {
		return
	}

	var req cloneVMRequest
	if !readOptionalJSON(w, r, &req) {
		return
	}

	destName := req.Name
	if destName == "" {
		var err error
		destName, err = s.nextCloneName(r.Context(), source)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if err := multipass.ValidateVMName(destName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Snapshot != "" {
		if err := multipass.ValidateVMName(req.Snapshot); err != nil {
			writeError(w, http.StatusBadRequest, "invalid snapshot name: "+err.Error())
			return
		}
	}

	job := launchJob{name: destName, action: "clone", actor: "user", detail: "source=" + source}
	if s.startLaunch(context.Background(), job, func(mp *multipass.Client) error {
		if _, err := mp.CloneVM(source, destName); err != nil {
			return fmt.Errorf("clone %s: %w", source, err)
		}
		if req.Snapshot != "" {
			if err := mp.RestoreSnapshot(destName, req.Snapshot); err != nil {
				return fmt.Errorf("cloned but failed to restore snapshot: %w", err)
			}
		}
		return nil
	}) == nil {
		writeError(w, http.StatusConflict, launchConflict)
		return
	}

	writeJSON(w, http.StatusAccepted, map[string]string{"name": destName, "message": "VM clone started"})
}

type vmTemplatesResponse struct {
	Templates map[string]bool `json:"templates"`
}

const templateProtectedMessage = "remove template tag before %s this VM"

func (s *Server) handleListVMTemplates(w http.ResponseWriter, r *http.Request) {
	// A temporary Multipass failure must not hide existing template tags.
	_, cfg, _ := s.inventory(r.Context())
	if cfg.VMTemplates == nil {
		cfg.VMTemplates = make(map[string]bool)
	}
	writeJSON(w, http.StatusOK, vmTemplatesResponse{Templates: cfg.VMTemplates})
}

type setVMTemplateRequest struct {
	Template *bool `json:"template"`
}

func (s *Server) handleSetVMTemplate(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}

	var req setVMTemplateRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Template == nil {
		writeError(w, http.StatusBadRequest, "template is required")
		return
	}

	vms, err := s.mp.ListVMs()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var vmState string
	for _, vm := range vms {
		if vm.Name == name {
			vmState = vm.State
			break
		}
	}
	if vmState == "" {
		writeError(w, http.StatusNotFound, "vm not found")
		return
	}
	if vmState != "Stopped" {
		writeError(w, http.StatusConflict, "vm must be stopped to update template tag")
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		if *req.Template {
			if next.VMTemplates == nil {
				next.VMTemplates = make(map[string]bool)
			}
			next.VMTemplates[name] = true
		} else {
			delete(next.VMTemplates, name)
		}
		return nil
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	s.reconcileTCPForwards()

	s.eventLog.EmitHTTPEvent(r, "config", "set_template", name, "success", fmt.Sprintf("template=%t", *req.Template))
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "template": *req.Template})
}

func (s *Server) isVMTemplate(name string) bool {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	return s.cfg.VMTemplates != nil && s.cfg.VMTemplates[name]
}

func (s *Server) templateProtectedError(action string) string {
	return fmt.Sprintf(templateProtectedMessage, action)
}

func (s *Server) guardTemplateMutation(w http.ResponseWriter, r *http.Request, name, action string) bool {
	if !s.isVMTemplate(name) {
		return false
	}
	msg := s.templateProtectedError(action)
	s.eventLog.EmitHTTPEvent(r, "vm", action, name, "failed", msg)
	writeError(w, http.StatusConflict, msg)
	return true
}

func (s *Server) templateNames() map[string]bool {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	templates := make(map[string]bool, len(s.cfg.VMTemplates))
	for name, tagged := range s.cfg.VMTemplates {
		if tagged {
			templates[name] = true
		}
	}
	return templates
}

// nextCloneName finds the next available clone name like "source-clone1", "source-clone2", etc.
func (s *Server) nextCloneName(ctx context.Context, source string) (string, error) {
	vms, err := s.mp.WithContext(ctx).ListVMs()
	if err != nil {
		return "", err
	}
	existing := make(map[string]bool)
	for _, vm := range vms {
		existing[vm.Name] = true
	}
	for _, l := range s.launches.list() {
		existing[l.Name] = true
	}
	for i := 1; ; i++ {
		suffix := fmt.Sprintf("-clone%d", i)
		name := source[:min(len(source), 63-len(suffix))] + suffix
		if !existing[name] {
			return name, nil
		}
	}
}

func (s *Server) handleListLaunches(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.launches.list())
}

func (s *Server) handleDismissLaunch(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !s.launches.dismiss(name) {
		writeError(w, http.StatusConflict, "cannot dismiss an active launch")
		return
	}
	writeMessage(w, "dismissed")
}

func (s *Server) handleStartVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.isVMTemplate(name) {
		msg := s.templateProtectedError("starting")
		s.eventLog.EmitHTTPEvent(r, "vm", "start", name, "failed", msg)
		writeError(w, http.StatusConflict, msg)
		return
	}
	if err := s.mp.StartVM(name); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "start", name, "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "start", name, "success", "")
	writeMessage(w, "VM started")
}

func (s *Server) handleStopVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if err := s.mp.StopVM(name); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "stop", name, "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "stop", name, "success", "")
	s.ptySessions.killAllSessions(name)
	writeMessage(w, "VM stopped")
}

func (s *Server) handleSuspendVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "suspending") {
		return
	}
	if err := s.mp.SuspendVM(name); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "suspend", name, "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "suspend", name, "success", "")
	writeMessage(w, "VM suspended")
}

type deleteVMRequest struct {
	Purge bool `json:"purge"`
}

func (s *Server) handleDeleteVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.isVMTemplate(name) {
		msg := s.templateProtectedError("deleting")
		s.eventLog.EmitHTTPEvent(r, "vm", "delete", name, "failed", msg)
		writeError(w, http.StatusConflict, msg)
		return
	}
	var req deleteVMRequest
	if !readOptionalJSON(w, r, &req) {
		return
	}
	if err := s.mp.DeleteVM(name, req.Purge); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "delete", name, "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	detail := ""
	if req.Purge {
		detail = "purge=true"
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "delete", name, "success", detail)
	s.ptySessions.killAllSessions(name)
	writeMessage(w, "VM deleted")
}

func (s *Server) handleRecoverVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "recovering") {
		return
	}
	if err := s.mp.RecoverVM(name); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "recover", name, "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "recover", name, "success", "")
	writeMessage(w, "VM recovered")
}

func (s *Server) handleStartAll(w http.ResponseWriter, r *http.Request) {
	vms, err := s.mp.ListVMs()
	if err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "start_all", "", "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	templates := s.templateNames()
	var started, skipped int
	var errs []string
	for _, vm := range vms {
		if vm.State != "Stopped" {
			continue
		}
		if templates[vm.Name] {
			skipped++
			continue
		}
		if err := s.mp.StartVM(vm.Name); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", vm.Name, err))
		} else {
			started++
		}
	}
	detail := fmt.Sprintf("started=%d skipped_templates=%d", started, skipped)
	if len(errs) > 0 {
		msg := "start-all errors: " + strings.Join(errs, "; ")
		s.eventLog.EmitHTTPEvent(r, "vm", "start_all", "", "failed", detail+": "+msg)
		writeError(w, http.StatusInternalServerError, msg)
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "start_all", "", "success", detail)
	writeMessage(w, "eligible stopped VMs started")
}

func (s *Server) handleStopAll(w http.ResponseWriter, r *http.Request) {
	if err := s.mp.StopAll(); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "stop_all", "", "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "stop_all", "", "success", "")
	writeMessage(w, "all running VMs stopped")
}

func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	if err := s.mp.PurgeDeleted(); err != nil {
		s.eventLog.EmitHTTPEvent(r, "vm", "purge", "", "failed", err.Error())
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.eventLog.EmitHTTPEvent(r, "vm", "purge", "", "success", "")
	writeMessage(w, "deleted VMs purged")
}

type execRequest struct {
	Command []string `json:"command"`
}

type execResponse struct {
	Stdout string `json:"stdout"`
}

func (s *Server) handleExecInVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "executing commands in") {
		return
	}
	var req execRequest
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Command) == 0 {
		writeError(w, http.StatusBadRequest, "command is required")
		return
	}
	output, err := s.mp.WithContext(r.Context()).ExecInVM(name, req.Command)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, execResponse{Stdout: output})
}

func (s *Server) handleGetVMConfig(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	cfg, err := s.mp.GetVMConfig(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

type resizeVMRequest struct {
	CPUs     *int `json:"cpus"`
	MemoryMB *int `json:"memory_mb"`
	DiskGB   *int `json:"disk_gb"`
}

func (s *Server) handleResizeVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "resizing") {
		return
	}
	var req resizeVMRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.CPUs == nil && req.MemoryMB == nil && req.DiskGB == nil {
		writeError(w, http.StatusBadRequest, "no changes requested")
		return
	}

	vm, err := s.mp.GetVMInfo(name)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}

	// CPU and memory changes require the VM to be stopped
	if (req.CPUs != nil || req.MemoryMB != nil) && vm.State != "Stopped" {
		writeError(w, http.StatusConflict, "VM must be stopped to change CPU or memory")
		return
	}

	if req.CPUs != nil && *req.CPUs < multipass.MinCPUCores {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("CPUs must be at least %d", multipass.MinCPUCores))
		return
	}

	if req.MemoryMB != nil {
		if *req.MemoryMB < multipass.MinResizeRAMMB {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("memory must be at least %d MB", multipass.MinResizeRAMMB))
			return
		}
		hostRes, hostErr := multipass.GetHostResources()
		if hostRes.TotalMemoryMB > 0 && int64(*req.MemoryMB) > hostRes.TotalMemoryMB {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("requested memory (%d MB) exceeds host capacity (%d MB)", *req.MemoryMB, hostRes.TotalMemoryMB))
			return
		}
		if hostErr != nil {
			s.logger.Warn("could not detect host resources for memory validation", "err", hostErr)
		}
	}

	if req.DiskGB != nil {
		if *req.DiskGB < multipass.MinDiskGB {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("disk must be at least %d GB", multipass.MinDiskGB))
			return
		}
		// Use multipass get for the configured disk size (info returns 0 when stopped)
		vmCfg, cfgErr := s.mp.GetVMConfig(name)
		if cfgErr == nil && vmCfg.DiskGB > 0 && int64(*req.DiskGB) < vmCfg.DiskGB {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("disk can only be increased, not decreased (current: %d GB)", vmCfg.DiskGB))
			return
		}
	}

	if req.CPUs != nil {
		if err := s.mp.SetVMCPUs(name, *req.CPUs); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to set CPUs: "+err.Error())
			return
		}
	}
	if req.MemoryMB != nil {
		if err := s.mp.SetVMMemory(name, *req.MemoryMB); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to set memory: "+err.Error())
			return
		}
	}
	if req.DiskGB != nil {
		if err := s.mp.SetVMDisk(name, *req.DiskGB); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to set disk: "+err.Error())
			return
		}
	}

	s.eventLog.EmitHTTPEvent(r, "vm", "resize", name, "success", "")
	writeMessage(w, "VM configuration updated")
}

func (s *Server) handleCloudInitStatus(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "executing commands in") {
		return
	}
	status, err := s.mp.WithContext(r.Context()).GetCloudInitStatus(name)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, status)
}
