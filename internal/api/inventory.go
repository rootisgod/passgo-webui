package api

import (
	"context"
	"maps"
	"net/http"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

// A dashboard refresh needs one Multipass inventory. Return only the metadata
// used by the browser, never the full configuration or its credentials.
type overviewResponse struct {
	InventoryError string             `json:"inventoryError,omitempty"`
	VMs            []multipass.VMInfo `json:"vms"`
	Launches       []LaunchStatus     `json:"launches"`
	Groups         []string           `json:"groups"`
	VMGroups       map[string]string  `json:"vmGroups"`
	Templates      map[string]bool    `json:"templates"`
	Profiles       []config.Profile   `json:"profiles"`
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	vms, cfg, err := s.inventory(r.Context())
	overview := overviewResponse{
		VMs: vms, Launches: s.launches.list(), Groups: cfg.Groups,
		VMGroups: cfg.VMGroups, Templates: cfg.VMTemplates, Profiles: cfg.GetProfiles(),
	}
	if err != nil {
		// Local configuration remains usable during an outage. A null VM
		// list is distinct from a successful inventory with zero guests.
		overview.InventoryError = err.Error()
	}
	writeJSON(w, http.StatusOK, overview)
}

// Never hold cfgMu across a Multipass command. Only a complete, successful
// inventory may prune metadata, and only if it hasn't changed during the call.
func (s *Server) inventory(ctx context.Context) ([]multipass.VMInfo, *config.Config, error) {
	s.cfgMu.Lock()
	groups := maps.Clone(s.cfg.VMGroups)
	templates := maps.Clone(s.cfg.VMTemplates)
	s.cfgMu.Unlock()

	vms, err := s.mp.WithContext(ctx).ListVMs()
	if err != nil {
		return nil, s.configSnapshot(), err
	}

	names := make(map[string]bool, len(vms))
	for _, vm := range vms {
		names[vm.Name] = true
	}
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	next := s.cfg.Clone()
	if maps.Equal(groups, next.VMGroups) {
		maps.DeleteFunc(next.VMGroups, func(vm, _ string) bool { return !names[vm] })
	}
	if maps.Equal(templates, next.VMTemplates) {
		maps.DeleteFunc(next.VMTemplates, func(vm string, _ bool) bool { return !names[vm] })
	}
	if len(next.VMGroups) != len(s.cfg.VMGroups) || len(next.VMTemplates) != len(s.cfg.VMTemplates) {
		// Cleanup is best effort. Keep serving the last committed metadata on
		// failure and retry on the next successful inventory.
		if err := s.commitConfigLocked(next); err != nil {
			return vms, s.cfg.Clone(), nil
		}
		return vms, next.Clone(), nil
	}
	return vms, next, nil
}
