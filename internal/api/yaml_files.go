package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type yamlDocument struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// HTTP and chat share the same create/update/delete checks. The package
// functions also enforce the filename and file type for direct callers.
type yamlFiles struct {
	label, dir string
	read       func(string, string) (string, error)
	write      func(string, string, string) error
	remove     func(string, string) error
}

func (s *Server) templates() yamlFiles {
	return yamlFiles{"template", s.cfg.CloudInitDir, multipass.ReadCloudInitTemplate, multipass.WriteCloudInitTemplate, multipass.DeleteCloudInitTemplate}
}

func (s *Server) playbooks() yamlFiles {
	return yamlFiles{"playbook", s.cfg.PlaybooksDir, multipass.ReadPlaybook, multipass.WritePlaybook, multipass.DeletePlaybook}
}

// Serialize the existence check and the rename with other writers and
// bundle imports. A concurrent create must never overwrite the winner.
func (s *Server) changeYAML(files yamlFiles, action string, doc yamlDocument) error {
	if files.dir == "" {
		return fmt.Errorf("%w: %s directory is not configured", fs.ErrInvalid, files.label)
	}
	if doc.Name == "" || (action != "delete" && doc.Content == "") {
		return fmt.Errorf("%w: name and content are required", fs.ErrInvalid)
	}
	s.filesMu.Lock()
	defer s.filesMu.Unlock()
	if action == "delete" {
		return files.remove(files.dir, doc.Name)
	}
	_, err := files.read(files.dir, doc.Name)
	switch action {
	case "create":
		if err == nil {
			return fmt.Errorf("%s already exists: %w", files.label, fs.ErrExist)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	case "update":
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown file operation %q", action)
	}
	return files.write(files.dir, doc.Name, doc.Content)
}

func (s *Server) handleYAMLChange(w http.ResponseWriter, r *http.Request, files yamlFiles) {
	var doc yamlDocument
	if r.Method != http.MethodDelete && !readJSON(w, r, &doc) {
		return
	}
	if r.Method != http.MethodPost {
		doc.Name = r.PathValue("name")
	}
	action := "create"
	switch r.Method {
	case http.MethodPut:
		action = "update"
	case http.MethodDelete:
		action = "delete"
	}
	if err := s.changeYAML(files, action, doc); err != nil {
		switch {
		case errors.Is(err, fs.ErrExist):
			writeError(w, http.StatusConflict, files.label+" already exists")
		case errors.Is(err, fs.ErrNotExist):
			writeError(w, http.StatusNotFound, files.label+" not found")
		case errors.Is(err, fs.ErrInvalid):
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			s.logger.Error("failed to change file", "operation", action, "name", doc.Name, "err", err)
			writeError(w, http.StatusInternalServerError, "failed to "+action+" "+files.label)
		}
		return
	}
	switch action {
	case "delete":
		writeMessage(w, files.label+" deleted")
	case "update":
		writeJSON(w, http.StatusOK, doc)
	case "create":
		writeJSON(w, http.StatusCreated, doc)
	}
}
