package api

import (
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
)

type downloadWriter struct {
	dst     io.Writer
	started bool
}

func (w *downloadWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.started = true
	return w.dst.Write(p)
}

func (s *Server) handleDownloadFile(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "downloading files from") {
		return
	}
	remotePath := r.URL.Query().Get("path")
	if remotePath == "" {
		writeError(w, http.StatusBadRequest, "path query parameter is required")
		return
	}
	if !validateRemotePath(remotePath) {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}

	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(remotePath)}))
	w.Header().Set("Content-Type", "application/octet-stream")
	out := downloadWriter{dst: w}
	if err := s.mp.WithContext(r.Context()).TransferFromVM(name, remotePath, &out); err != nil {
		s.logger.Error("file download failed", "err", err, "vm", name, "path", remotePath)
		if out.started {
			// Once a body has started, a JSON error would be appended to a
			// corrupt file. Abort the HTTP stream so clients reject it.
			panic(http.ErrAbortHandler)
		}
		w.Header().Del("Content-Disposition")
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func (s *Server) handleUploadFile(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "uploading files to") {
		return
	}

	// Bound the entire request as well as the file; larger parts must not fill disk.
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadFileSize+maxRequestBodySize)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		writeBodyError(w, err)
		return
	}

	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file is required")
		return
	}
	defer file.Close()
	if header.Size > maxUploadFileSize {
		writeError(w, http.StatusRequestEntityTooLarge, "file exceeds 32 MiB")
		return
	}

	destDir := r.FormValue("path")
	if destDir == "" {
		destDir = "/home/ubuntu"
	}
	if !validateRemotePath(destDir) {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}

	if header.Filename == "" || header.Filename == "." || header.Filename == ".." || strings.ContainsAny(header.Filename, "/\\\x00\r\n") {
		writeError(w, http.StatusBadRequest, "invalid filename")
		return
	}
	remotePath := path.Join(destDir, header.Filename)

	if err := s.mp.WithContext(r.Context()).TransferToVM(name, remotePath, file); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	writeMessage(w, fmt.Sprintf("uploaded %s to %s", header.Filename, remotePath))
}

type fileEntry struct {
	Name        string `json:"name"`
	Size        string `json:"size"`
	Permissions string `json:"permissions"`
	Modified    string `json:"modified"`
	IsDir       bool   `json:"isDir"`
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "listing files on") {
		return
	}
	dirPath := r.URL.Query().Get("path")
	if dirPath == "" {
		dirPath = "/home/ubuntu"
	}
	if !validateRemotePath(dirPath) {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}

	// Machine-readable fields avoid parsing localized ls columns, losing
	// whitespace in names or treating symlink targets as part of a name.
	output, err := s.mp.WithContext(r.Context()).ExecInVM(name, []string{
		"find", "-H", dirPath, "-mindepth", "1", "-maxdepth", "1", "-printf", `%M\0%s\0%TY-%Tm-%Td %TH:%TM\0%f\0`,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	entries, err := parseGuestFiles(output)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func parseGuestFiles(output string) ([]fileEntry, error) {
	entries := []fileEntry{}
	for output != "" {
		var fields [4]string
		for i := range fields {
			var ok bool
			fields[i], output, ok = strings.Cut(output, "\x00")
			if !ok {
				return nil, fmt.Errorf("incomplete guest directory listing")
			}
		}
		entries = append(entries, fileEntry{
			Permissions: fields[0], Size: fields[1], Modified: fields[2], Name: fields[3], IsDir: strings.HasPrefix(fields[0], "d"),
		})
	}
	slices.SortFunc(entries, func(a, b fileEntry) int { return strings.Compare(a.Name, b.Name) })
	return entries, nil
}

type mkdirRequest struct {
	Path string `json:"path"`
}

// handleMkdirInVM creates a directory on the VM for use as a mount target or
// general workspace. Runs via sudo so paths like /mnt/... work — multipass's
// default user has passwordless sudo, which is the same privilege level the
// interactive user gets via `multipass shell`.
func (s *Server) handleMkdirInVM(w http.ResponseWriter, r *http.Request) {
	name, ok := validVMName(w, r, "name")
	if !ok {
		return
	}
	if s.guardTemplateMutation(w, r, name, "creating directories in") {
		return
	}
	var req mkdirRequest
	if !readJSON(w, r, &req) {
		return
	}
	if req.Path == "" {
		writeError(w, http.StatusBadRequest, "path is required")
		return
	}
	if !validateRemotePath(req.Path) {
		writeError(w, http.StatusBadRequest, "invalid path")
		return
	}
	if _, err := s.mp.WithContext(r.Context()).ExecInVM(name, []string{"sudo", "mkdir", "-p", "--", req.Path}); err != nil {
		if s.eventLog != nil {
			s.eventLog.EmitEvent("vm", "mkdir", "user", name, "failed", req.Path+": "+err.Error())
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.eventLog != nil {
		s.eventLog.EmitEvent("vm", "mkdir", "user", name, "success", req.Path)
	}
	writeMessage(w, "directory created")
}

// Remote paths are absolute Linux paths. A pair of dots in a filename
// is fine, but a parent directory segment is not.
func validateRemotePath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.Contains(p+"/", "/../") && !strings.ContainsAny(p, "\x00\r\n")
}
