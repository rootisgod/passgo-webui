package api

import (
	"net/http"
	"os"
	"time"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

func (s *Server) handleListNetworks(w http.ResponseWriter, r *http.Request) {
	networks, err := s.mp.ListNetworks()
	if err != nil {
		// Networks can fail on some platforms; return empty list rather than error
		writeJSON(w, http.StatusOK, []any{})
		return
	}
	writeJSON(w, http.StatusOK, networks)
}

func (s *Server) handleFindImages(w http.ResponseWriter, r *http.Request) {
	images, err := s.mp.FindImages()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, images)
}

type versionResponse struct {
	Version    string `json:"version"`
	BuildTime  string `json:"build_time"`
	GitCommit  string `json:"git_commit"`
	Hostname   string `json:"hostname"`
	ServerTime string `json:"server_time"`
	Timezone   string `json:"timezone"`
}

func (s *Server) handleHostResources(w http.ResponseWriter, r *http.Request) {
	res, err := multipass.GetHostResources()
	if err != nil {
		// Log partial failures but still return whatever data we collected
		s.logger.Warn("host resources", "error", err)
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetVMDefaults(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.configSnapshot().VMDefaults)
}

func (s *Server) handleUpdateVMDefaults(w http.ResponseWriter, r *http.Request) {
	var req config.VMDefaults
	if !readJSON(w, r, &req) {
		return
	}
	if req.CPUs < 1 {
		req.CPUs = 1
	}
	if req.MemoryMB < 512 {
		req.MemoryMB = 512
	}
	if req.DiskGB < 1 {
		req.DiskGB = 1
	}
	if err := s.updateConfig(func(next *config.Config) error {
		next.VMDefaults = &req
		return nil
	}); err != nil {
		writeConfigError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	hostname, _ := os.Hostname()
	now := time.Now()
	zone, _ := now.Zone()
	writeJSON(w, http.StatusOK, versionResponse{
		Version:    s.version,
		BuildTime:  s.buildTime,
		GitCommit:  s.gitCommit,
		Hostname:   hostname,
		ServerTime: now.Format(time.RFC3339),
		Timezone:   zone,
	})
}
