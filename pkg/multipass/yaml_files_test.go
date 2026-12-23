package multipass

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestManagedYAMLReplacesFilesPrivately(t *testing.T) {
	for kind, write := range map[string]func(string, string, string) error{"template": WriteCloudInitTemplate, "playbook": WritePlaybook} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			if err := write(dir, "file.yml", "first"); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "file.yml")
			// On Windows FileInfo from os.Stat can defer looking up the
			// file identity by name. Capture it from the open handle.
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			old, err := file.Stat()
			file.Close()
			if err != nil {
				t.Fatal(err)
			}
			if err := write(dir, "file.yml", "second"); err != nil {
				t.Fatal(err)
			}
			current, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if os.SameFile(old, current) {
				t.Error("truncated the original file in place")
			}
			if runtime.GOOS != "windows" && current.Mode().Perm()&0077 != 0 {
				t.Error("saved content is readable by other users")
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
				t.Fatalf("temporary files left behind: %v, %v", files, err)
			}
		})
	}
}

func TestManagedYAMLRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "external.yml")
	const original = "#cloud-config\n"
	if err := os.WriteFile(target, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "link.yml")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, read := range []func(string, string) (string, error){ReadCloudInitTemplate, ReadPlaybook} {
		if _, err := read(dir, "link.yml"); err == nil {
			t.Error("followed symlink on read")
		}
	}
	for _, write := range []func(string, string, string) error{WriteCloudInitTemplate, WritePlaybook} {
		if err := write(dir, "link.yml", "replace"); err == nil {
			t.Error("accepted symlink on save")
		}
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != original {
		t.Error("external file was changed")
	}
	if names, err := ListPlaybooks(dir); err != nil || len(names) > 0 {
		t.Fatalf("listed link as a playbook: %v", names)
	}
}
