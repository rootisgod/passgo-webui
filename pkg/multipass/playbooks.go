package multipass

import (
	"fmt"
	"slices"
)

func sanitizePlaybookName(baseDir, name string) (string, error) {
	return yamlPath(baseDir, name, "playbook")
}

// ListPlaybooks returns sorted .yml/.yaml filenames from baseDir.
func ListPlaybooks(baseDir string) ([]string, error) {
	names, err := ListYAMLFiles(baseDir)
	if err != nil {
		return nil, fmt.Errorf("read playbooks dir: %w", err)
	}
	return slices.DeleteFunc(names, func(name string) bool {
		return ValidatePlaybookFilename(name) != nil
	}), nil
}

// ReadPlaybook reads the content of a playbook file by name from baseDir.
func ReadPlaybook(baseDir, name string) (string, error) {
	path, err := sanitizePlaybookName(baseDir, name)
	if err != nil {
		return "", err
	}
	data, err := readYAMLFile(path)
	if err != nil {
		return "", fmt.Errorf("read playbook: %w", err)
	}
	return string(data), nil
}

// WritePlaybook writes content to a playbook file in baseDir. Creates the directory if needed.
func WritePlaybook(baseDir, name, content string) error {
	path, err := sanitizePlaybookName(baseDir, name)
	if err != nil {
		return err
	}
	return writeYAMLFile(path, content)
}

// DeletePlaybook removes a playbook file from baseDir.
func DeletePlaybook(baseDir, name string) error {
	path, err := sanitizePlaybookName(baseDir, name)
	if err != nil {
		return err
	}
	return deleteYAMLFile(path)
}
