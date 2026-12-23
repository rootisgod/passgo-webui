package multipass

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ListManagedTemplates includes drafts in the editor even if a missing
// #cloud-config header keeps them out of the launch picker.
func ListManagedTemplates(dir string) ([]TemplateOption, error) {
	names, err := ListYAMLFiles(dir)
	if err != nil {
		return nil, err
	}
	options := make([]TemplateOption, 0, len(names))
	for _, name := range names {
		if path, err := sanitizeTemplateName(dir, name); err == nil {
			options = append(options, TemplateOption{Label: name, Path: path})
		}
	}
	return options, nil
}

// ScanCloudInitTemplates finds YAML files with "#cloud-config" header in the given directories.
func (c *Client) ScanCloudInitTemplates(searchDirs []string) ([]TemplateOption, error) {
	seen := make(map[string]struct{})
	var options []TemplateOption

	for _, dir := range searchDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			c.logger.Debug("skip cloud-init dir", "dir", dir, "err", err)
			continue
		}

		for _, entry := range entries {
			if !entry.Type().IsRegular() {
				continue
			}
			name := entry.Name()
			lower := strings.ToLower(name)
			if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
				continue
			}

			path := filepath.Join(dir, name)
			absPath, err := filepath.Abs(path)
			if err != nil {
				continue
			}
			if _, ok := seen[absPath]; ok {
				continue
			}
			if !hasCloudConfigHeader(absPath) {
				continue
			}
			seen[absPath] = struct{}{}
			options = append(options, TemplateOption{Label: name, Path: absPath})
		}
	}

	return options, nil
}

func hasCloudConfigHeader(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text()) == "#cloud-config"
	}
	return false
}

// GetAllCloudInitTemplates returns templates from configured directories.
func (c *Client) GetAllCloudInitTemplates(configuredDirs []string) ([]TemplateOption, error) {
	var dirs []string
	dirs = append(dirs, configuredDirs...)

	if exePath, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exePath))
	}
	if cwd, err := os.Getwd(); err == nil {
		dirs = append(dirs, cwd)
	}

	// Deduplicate
	seen := make(map[string]struct{})
	var unique []string
	for _, d := range dirs {
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		unique = append(unique, abs)
	}

	return c.ScanCloudInitTemplates(unique)
}

// CloneRepoAndScanYAMLs shallow-clones a repo and returns cloud-init templates found.
func (c *Client) CloneRepoAndScanYAMLs(repoURL string) ([]TemplateOption, string, error) {
	if repoURL == "" {
		return nil, "", fmt.Errorf("empty repo URL")
	}

	tmpDir, err := os.MkdirTemp("", "passgo-web-cloudinit-*")
	if err != nil {
		return nil, "", fmt.Errorf("create temp dir: %w", err)
	}

	if err := cloneRepo(repoURL, tmpDir); err != nil {
		os.RemoveAll(tmpDir)
		return nil, "", err
	}

	var options []TemplateOption
	filepath.WalkDir(tmpDir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".yml") && !strings.HasSuffix(lower, ".yaml") {
			return nil
		}
		rel, _ := filepath.Rel(tmpDir, path)
		options = append(options, TemplateOption{Label: "repo/" + rel, Path: path})
		return nil
	})

	return options, tmpDir, nil
}

func cloneRepo(repoURL, dest string) error {
	cmd := newGitCommand("clone", "--depth", "1", repoURL, dest)
	return cmd.Run()
}

// CleanupTempDirs removes temporary directories.
func CleanupTempDirs(dirs []string) {
	for _, d := range dirs {
		if d != "" {
			os.RemoveAll(d)
		}
	}
}

// ValidateCloudInitYAML checks that content is valid cloud-init YAML.
// Returns nil if valid, or an error describing the problem.
func ValidateCloudInitYAML(content string) error {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return fmt.Errorf("content is empty")
	}
	lines := strings.SplitN(trimmed, "\n", 2)
	if strings.TrimSpace(lines[0]) != "#cloud-config" {
		return fmt.Errorf("first line must be '#cloud-config'")
	}
	// Parse as YAML to catch syntax errors
	var doc any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return fmt.Errorf("invalid YAML: %w", err)
	}
	return nil
}

func sanitizeTemplateName(baseDir, name string) (string, error) {
	return yamlPath(baseDir, name, "template")
}

// ReadLaunchTemplate reads a previously discovered file without following
// symlinks outside its template directory. Discovered names can have spaces.
func ReadLaunchTemplate(path string) ([]byte, error) {
	data, err := readYAMLFile(path)
	if err != nil {
		return nil, err
	}
	if first, _, _ := strings.Cut(string(data), "\n"); strings.TrimSpace(first) != "#cloud-config" {
		return nil, fmt.Errorf("missing #cloud-config header")
	}
	return data, nil
}

// ReadCloudInitTemplate reads the content of a template file by name from baseDir.
func ReadCloudInitTemplate(baseDir, name string) (string, error) {
	path, err := sanitizeTemplateName(baseDir, name)
	if err != nil {
		return "", err
	}
	data, err := readYAMLFile(path)
	if err != nil {
		return "", fmt.Errorf("read template: %w", err)
	}
	return string(data), nil
}

// WriteCloudInitTemplate writes content to a template file in baseDir. Creates the directory if needed.
func WriteCloudInitTemplate(baseDir, name, content string) error {
	path, err := sanitizeTemplateName(baseDir, name)
	if err != nil {
		return err
	}
	return writeYAMLFile(path, content)
}

// DeleteCloudInitTemplate removes a template file from baseDir.
func DeleteCloudInitTemplate(baseDir, name string) error {
	path, err := sanitizeTemplateName(baseDir, name)
	if err != nil {
		return err
	}
	return deleteYAMLFile(path)
}
