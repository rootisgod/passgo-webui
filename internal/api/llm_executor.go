package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

// progressFn is called during long-running tool execution to send progress updates.
type progressFn func(line string)

// executeTool dispatches a tool call to the corresponding multipass.Client method.
// Tool-level errors are returned as JSON strings (not Go errors) so the LLM can
// explain failures to the user. Only truly unexpected errors return as Go errors.
func (s *Server) executeTool(toolName string, argsJSON string) (string, error) {
	return s.executeToolWithProgress(toolName, argsJSON, nil)
}

// executeToolWithProgress is like executeTool but accepts a progress callback
// for long-running operations (exec_command, create_vm).
func (s *Server) executeToolWithProgress(toolName string, argsJSON string, progress progressFn) (string, error) {
	result, err := s.executeToolWithContext(context.Background(), toolName, argsJSON, progress)
	if err != nil && allowedTools[toolName] {
		return toolError(err), nil
	}
	return result, err
}

// Keep execution failures as Go errors until after the audit and stream
// status have been determined. Only the model needs a JSON error envelope.
func (s *Server) executeToolWithContext(ctx context.Context, toolName, argsJSON string, progress progressFn) (string, error) {
	mp := s.mp.WithContext(ctx)
	if !allowedTools[toolName] {
		return "", fmt.Errorf("unknown tool: %s", toolName)
	}

	switch toolName {
	case "list_vms":
		vms, err := mp.ListVMs()
		if err != nil {
			return "", err
		}
		return toJSON(vms), nil

	case "get_vm_info":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		vm, err := mp.GetVMInfo(args.Name)
		if err != nil {
			return "", err
		}
		return toJSON(vm), nil

	case "start_vm", "stop_vm", "suspend_vm", "delete_vm", "recover_vm":
		var args struct {
			Name  string `json:"name"`
			Purge bool   `json:"purge"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if toolName != "stop_vm" && s.isVMTemplate(args.Name) {
			return "", fmt.Errorf(templateProtectedMessage, "modifying")
		}
		var err error
		var status string
		switch toolName {
		case "start_vm":
			status, err = "started", mp.StartVM(args.Name)
		case "stop_vm":
			status, err = "stopped", mp.StopVM(args.Name)
		case "suspend_vm":
			status, err = "suspended", mp.SuspendVM(args.Name)
		case "delete_vm":
			status, err = "deleted", mp.DeleteVM(args.Name, args.Purge)
			if args.Purge {
				status = "purged"
			}
		case "recover_vm":
			status, err = "recovered", mp.RecoverVM(args.Name)
		}
		if err != nil {
			return "", err
		}
		if s.ptySessions != nil && (toolName == "stop_vm" || toolName == "delete_vm") {
			s.ptySessions.killAllSessions(args.Name)
		}
		return toJSON(map[string]string{"status": status, "vm": args.Name}), nil

	case "create_vm":
		var args struct {
			Name      string `json:"name"`
			Image     string `json:"image"`
			CPUs      int    `json:"cpus"`
			MemoryMB  int    `json:"memory_mb"`
			DiskGB    int    `json:"disk_gb"`
			CloudInit string `json:"cloud_init"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}

		vmName := multipass.ResolveLaunchName(args.Name)
		if err := multipass.ValidateVMName(vmName); err != nil {
			return "", err
		}
		// Chat historically accepted built-ins by their short filename.
		if args.CloudInit != "" && !strings.HasPrefix(args.CloudInit, "builtin:") {
			if _, err := s.builtinTemplatesFS.ReadFile("cloud-init/" + args.CloudInit); err == nil {
				args.CloudInit = "builtin:" + args.CloudInit
			}
		}
		req := createVMRequest{Release: args.Image, CPUs: args.CPUs, MemoryMB: args.MemoryMB, DiskGB: args.DiskGB, CloudInit: &args.CloudInit}
		opts, err := req.resolve(s.configSnapshot())
		if err != nil {
			return "", err
		}
		done, err := s.createVM(ctx, vmName, opts, "llm_agent")
		if err != nil {
			return "", err
		}
		if done == nil {
			return "", errors.New(launchConflict)
		}
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case err := <-done:
				if err != nil {
					return "", err
				}
				return toJSON(map[string]string{"status": "created", "vm": vmName}), nil
			case <-ticker.C:
				if progress != nil {
					progress(fmt.Sprintf("Still creating VM '%s'...", vmName))
				}
			}
		}

	case "exec_command":
		var args struct {
			VM      string   `json:"vm"`
			Command []string `json:"command"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if s.isVMTemplate(args.VM) {
			return "", fmt.Errorf(templateProtectedMessage, "executing commands in")
		}
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		output, err := mp.ExecInVMStreaming(ctx, args.VM, args.Command, progress)
		if err != nil {
			return "", err
		}
		return toJSON(map[string]string{"output": output}), nil

	case "create_snapshot":
		var args struct {
			VM      string `json:"vm"`
			Name    string `json:"name"`
			Comment string `json:"comment"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if s.isVMTemplate(args.VM) {
			return "", fmt.Errorf(templateProtectedMessage, "creating snapshots for")
		}
		if err := mp.CreateSnapshot(args.VM, args.Name, args.Comment); err != nil {
			return "", err
		}
		return fmt.Sprintf(`{"status":"created","vm":"%s","snapshot":"%s"}`, args.VM, args.Name), nil

	case "list_snapshots":
		var args struct {
			VM string `json:"vm"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		snaps, err := mp.ListSnapshots(args.VM)
		if err != nil {
			return "", err
		}
		return toJSON(snaps), nil

	case "restore_snapshot":
		var args struct {
			VM       string `json:"vm"`
			Snapshot string `json:"snapshot"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if s.isVMTemplate(args.VM) {
			return "", fmt.Errorf(templateProtectedMessage, "restoring snapshots for")
		}
		if err := mp.RestoreSnapshot(args.VM, args.Snapshot); err != nil {
			return "", err
		}
		return fmt.Sprintf(`{"status":"restored","vm":"%s","snapshot":"%s"}`, args.VM, args.Snapshot), nil

	case "delete_snapshot":
		var args struct {
			VM       string `json:"vm"`
			Snapshot string `json:"snapshot"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if s.isVMTemplate(args.VM) {
			return "", fmt.Errorf(templateProtectedMessage, "deleting snapshots from")
		}
		if err := mp.DeleteSnapshot(args.VM, args.Snapshot); err != nil {
			return "", err
		}
		return fmt.Sprintf(`{"status":"deleted","vm":"%s","snapshot":"%s"}`, args.VM, args.Snapshot), nil

	case "list_networks":
		nets, err := mp.ListNetworks()
		if err != nil {
			return "", err
		}
		return toJSON(nets), nil

	case "list_groups":
		cfg := s.configSnapshot()
		groups := cfg.Groups
		vmGroups := cfg.VMGroups
		return toJSON(map[string]any{"groups": groups, "vm_groups": vmGroups}), nil

	case "create_group":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if err := s.updateConfig(func(next *config.Config) error {
			return next.AddGroup(args.Name)
		}); err != nil {
			return "", err
		}
		return toJSON(map[string]string{"status": "created", "group": args.Name}), nil

	case "rename_group":
		var args struct {
			OldName string `json:"old_name"`
			NewName string `json:"new_name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if err := s.updateConfig(func(next *config.Config) error {
			return next.RenameGroup(args.OldName, args.NewName)
		}); err != nil {
			return "", err
		}
		return toJSON(map[string]string{"status": "renamed", "old_name": args.OldName, "new_name": args.NewName}), nil

	case "delete_group":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if err := s.updateConfig(func(next *config.Config) error {
			return next.DeleteGroup(args.Name)
		}); err != nil {
			return "", err
		}
		return toJSON(map[string]string{"status": "deleted", "group": args.Name}), nil

	case "assign_vm_to_group":
		var args struct {
			VM    string `json:"vm"`
			Group string `json:"group"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		if err := s.updateConfig(func(next *config.Config) error {
			return next.AssignVMGroup(args.VM, args.Group)
		}); err != nil {
			return "", err
		}
		action := "assigned"
		if args.Group == "" {
			action = "unassigned"
		}
		return toJSON(map[string]string{"status": action, "vm": args.VM, "group": args.Group}), nil

	case "list_cloud_init_templates":
		templates, err := s.templateOptions(false)
		if err != nil {
			return "", err
		}
		return toJSON(templates), nil

	case "get_cloud_init_template":
		var args struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		doc, err := s.cloudInitTemplate(args.Name, args.Source)
		if err != nil {
			return "", err
		}
		return toJSON(doc), nil

	case "list_playbooks":
		names, err := multipass.ListPlaybooks(s.cfg.PlaybooksDir)
		if err != nil {
			return "", err
		}
		type entry struct {
			Name string `json:"name"`
		}
		entries := make([]entry, len(names))
		for i, n := range names {
			entries[i] = entry{Name: n}
		}
		return toJSON(entries), nil

	case "get_playbook":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		content, err := multipass.ReadPlaybook(s.cfg.PlaybooksDir, args.Name)
		if err != nil {
			return "", err
		}
		return toJSON(map[string]string{"name": args.Name, "content": content}), nil

	case "create_cloud_init_template", "update_cloud_init_template", "delete_cloud_init_template",
		"create_playbook", "update_playbook", "delete_playbook":
		var doc yamlDocument
		if err := json.Unmarshal([]byte(argsJSON), &doc); err != nil {
			return "", fmt.Errorf("invalid arguments: %w", err)
		}
		action, kind, _ := strings.Cut(toolName, "_")
		files := s.playbooks()
		if kind == "cloud_init_template" {
			files = s.templates()
			if action != "delete" {
				if err := multipass.ValidateCloudInitYAML(doc.Content); err != nil {
					return "", fmt.Errorf("invalid cloud-init content: %w", err)
				}
			}
		}
		if err := s.changeYAML(files, action, doc); err != nil {
			return "", err
		}
		return toJSON(map[string]string{"status": action + "d", files.label: doc.Name}), nil

	default:
		return "", fmt.Errorf("unhandled tool: %s", toolName)
	}
}

func toolError(err error) string {
	data, _ := json.Marshal(errorResponse{Error: err.Error()})
	return string(data)
}

func toJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return toolError(fmt.Errorf("marshal error: %w", err))
	}
	return string(b)
}
