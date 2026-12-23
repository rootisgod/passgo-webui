package api

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type cloudInitTemplateResponse struct {
	Name    string `json:"name"`
	Content string `json:"content"`
	BuiltIn bool   `json:"builtIn,omitempty"`
}

// The launch picker also discovers templates next to the executable and
// in the working directory. The editor can only modify its own library.
func (s *Server) templateOptions(managed bool) ([]multipass.TemplateOption, error) {
	var templates []multipass.TemplateOption
	var err error
	if managed {
		templates, err = multipass.ListManagedTemplates(s.cfg.CloudInitDir)
	} else {
		templates, err = s.mp.GetAllCloudInitTemplates([]string{s.cfg.CloudInitDir})
	}
	if err != nil {
		return nil, err
	}
	if templates == nil {
		templates = []multipass.TemplateOption{}
	}
	entries, _ := s.builtinTemplatesFS.ReadDir("cloud-init")
	for _, entry := range entries {
		if !entry.IsDir() {
			templates = append(templates, multipass.TemplateOption{
				Label: entry.Name(), Path: "builtin:" + entry.Name(), BuiltIn: true,
			})
		}
	}
	return templates, nil
}

func (s *Server) handleListCloudInitTemplates(w http.ResponseWriter, r *http.Request) {
	templates, err := s.templateOptions(r.URL.Query().Get("managed") == "true")
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list cloud-init templates")
		return
	}
	writeJSON(w, http.StatusOK, templates)
}

func (s *Server) cloudInitTemplate(name, source string) (cloudInitTemplateResponse, error) {
	result := cloudInitTemplateResponse{Name: name}
	switch source {
	case "", "builtin":
		// Unqualified requests retain the original built-in-first lookup.
		data, err := s.builtinTemplatesFS.ReadFile("cloud-init/" + name)
		if err == nil {
			result.Content, result.BuiltIn = string(data), true
			return result, nil
		}
		if source == "builtin" {
			return result, fs.ErrNotExist
		}
	case "custom":
	default:
		return result, fmt.Errorf("%w: unknown template source", fs.ErrInvalid)
	}
	if s.cfg.CloudInitDir == "" {
		return result, fs.ErrNotExist
	}
	content, err := multipass.ReadCloudInitTemplate(s.cfg.CloudInitDir, name)
	result.Content = content
	return result, err
}

func (s *Server) handleGetCloudInitTemplate(w http.ResponseWriter, r *http.Request) {
	doc, err := s.cloudInitTemplate(r.PathValue("name"), r.URL.Query().Get("source"))
	switch {
	case errors.Is(err, fs.ErrInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, fs.ErrNotExist):
		writeError(w, http.StatusNotFound, "template not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "unable to read template")
	default:
		writeJSON(w, http.StatusOK, doc)
	}
}

func (s *Server) handleCloudInitChange(w http.ResponseWriter, r *http.Request) {
	s.handleYAMLChange(w, r, s.templates())
}
