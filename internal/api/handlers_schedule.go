package api

import (
	"errors"
	"net/http"

	"github.com/rootisgod/passgo-web/internal/config"
)

func (s *Server) handleRunScheduleNow(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	entry, err := s.scheduler.runNow(id)
	if errors.Is(err, errScheduleBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeConfigError(w, err)
		return
	}
	message := map[string]string{
		"success": "schedule executed", "partial": "some VM operations failed",
		"failed": "schedule failed", "no_targets": "no matching VMs", "queued": "playbook queued",
	}[entry.Result]
	writeJSON(w, http.StatusOK, struct {
		historyEntry
		Message string `json:"message"`
	}{entry, message})
}

func (s *Server) handleScheduleHistory(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.scheduler.getHistory())
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request) {
	schedules := s.configSnapshot().GetSchedules()
	writeJSON(w, http.StatusOK, schedules)
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request) {
	var sched config.Schedule
	if !readJSON(w, r, &sched) {
		return
	}

	if err := s.updateConfig(func(next *config.Config) error {
		return next.AddSchedule(sched)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "create_schedule", sched.Name, "success", "")
	writeJSON(w, http.StatusCreated, sched)
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	var sched config.Schedule
	if !readJSON(w, r, &sched) {
		return
	}
	sched.ID = id

	if err := s.updateConfig(func(next *config.Config) error {
		return next.UpdateSchedule(sched)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "update_schedule", sched.Name, "success", "")
	writeJSON(w, http.StatusOK, sched)
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	if err := s.updateConfig(func(next *config.Config) error {
		return next.DeleteSchedule(id)
	}); err != nil {
		writeConfigError(w, err)
		return
	}

	s.eventLog.EmitHTTPEvent(r, "config", "delete_schedule", id, "success", "")
	writeMessage(w, "schedule deleted")
}
