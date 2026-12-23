package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/rootisgod/passgo-web/pkg/multipass"
	"gopkg.in/yaml.v3"
)

var errNoInventoryTargets = errors.New("no selected VMs are running with an IPv4 address")

type inventoryGroup struct {
	Vars     map[string]string            `yaml:"vars,omitempty"`
	Hosts    map[string]map[string]string `yaml:"hosts"`
	Children map[string]inventoryGroup    `yaml:"children,omitempty"`
}

// A nil filter is reserved for downloading all hosts. An explicitly empty
// selection must never broaden an Ansible run to every running VM.
func (s *Server) generateInventoryYAMLContext(ctx context.Context, filterVMs []string, user, sshKeyPath string) (string, error) {
	if filterVMs != nil && len(filterVMs) == 0 {
		return "", fmt.Errorf("no VMs selected")
	}
	vms, err := s.mp.WithContext(ctx).ListVMs()
	if err != nil {
		return "", fmt.Errorf("failed to list VMs: %w", err)
	}
	cfg := s.configSnapshot()
	filter := make(map[string]bool, len(filterVMs))
	for _, vm := range filterVMs {
		filter[vm] = true
	}

	all := inventoryGroup{
		Vars:     map[string]string{"ansible_user": user},
		Hosts:    make(map[string]map[string]string),
		Children: make(map[string]inventoryGroup),
	}
	if sshKeyPath != "" {
		all.Vars["ansible_ssh_private_key_file"] = sshKeyPath
	}
	for _, vm := range vms {
		if vm.State != "Running" || len(vm.IPv4) == 0 || vm.IPv4[0] == "" || cfg.VMTemplates[vm.Name] {
			continue
		}
		if filterVMs != nil && !filter[vm.Name] {
			continue
		}
		all.Hosts[vm.Name] = map[string]string{"ansible_host": vm.IPv4[0]}
		if group := cfg.VMGroups[vm.Name]; group != "" {
			if _, ok := all.Children[group]; !ok {
				all.Children[group] = inventoryGroup{Hosts: make(map[string]map[string]string)}
			}
			all.Children[group].Hosts[vm.Name] = map[string]string{}
		}
	}
	if filterVMs != nil && len(all.Hosts) == 0 {
		return "", errNoInventoryTargets
	}

	// Labels, users and SSH key paths are data. Let the YAML encoder quote
	// values such as "yes", colons and paths containing comment characters.
	var b strings.Builder
	encoder := yaml.NewEncoder(&b)
	encoder.SetIndent(2)
	if err := encoder.Encode(map[string]inventoryGroup{"all": all}); err != nil {
		return "", fmt.Errorf("encode inventory: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}

func (s *Server) handleAnsibleInventory(w http.ResponseWriter, r *http.Request) {
	defaults := s.configSnapshot().VMDefaults
	user := r.URL.Query().Get("user")
	if user == "" {
		user = "ubuntu"
	}
	sshKey := r.URL.Query().Get("ssh_key")
	if sshKey == "" && defaults != nil {
		sshKey = defaults.SSHPrivateKey
	}
	if sshKey == "" {
		sshKey = multipass.FindMultipassSSHKey()
	}

	filterVMs := r.URL.Query()["vm"]
	for _, vm := range filterVMs {
		if err := multipass.ValidateVMName(vm); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	inventory, err := s.generateInventoryYAMLContext(r.Context(), filterVMs, user, sshKey)
	if errors.Is(err, errNoInventoryTargets) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/x-yaml")
	w.Header().Set("Content-Disposition", `attachment; filename="inventory.yml"`)
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(inventory))
}
