package multipass

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var yamlNamePattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

// Cloud-init and Ansible manage single files in separate directories. Use
// the same filename contract for file operations and saved references.
func validateYAMLName(name, kind string) error {
	if !filepath.IsLocal(name) || strings.Contains(name, "..") || !yamlNamePattern.MatchString(name) {
		return fmt.Errorf("%w: invalid %s name", fs.ErrInvalid, kind)
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".yaml", ".yml":
		return nil
	default:
		return fmt.Errorf("%w: %s name must end in .yml or .yaml", fs.ErrInvalid, kind)
	}
}

func yamlPath(baseDir, name, kind string) (string, error) {
	if baseDir == "" {
		return "", fmt.Errorf("%s directory is not configured", kind)
	}
	if err := validateYAMLName(name, kind); err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(baseDir, name))
}

// ListYAMLFiles returns regular YAML files in filename order. Include
// uneditable names so backup can report an error instead of silently
// skipping files that cannot be restored.
func ListYAMLFiles(dir string) ([]string, error) {
	names := []string{}
	if dir == "" {
		return names, nil
	}
	// On Windows ReadDir can report a regular file as a missing directory.
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("configured path is not a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		switch strings.ToLower(filepath.Ext(entry.Name())) {
		case ".yml", ".yaml":
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

func checkYAMLFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: %q is not a regular file", fs.ErrInvalid, filepath.Base(path))
	}
	return nil
}

func readYAMLFile(path string) ([]byte, error) {
	if err := checkYAMLFile(path); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.Base(path))
}

// Write a private temporary file alongside its destination. Readers can
// continue using the old version until all new content is safely written.
func writeYAMLFile(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := checkYAMLFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".passgo-yaml-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(content)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func deleteYAMLFile(path string) error {
	if err := checkYAMLFile(path); err != nil {
		return err
	}
	return os.Remove(path)
}
