package api

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/rootisgod/passgo-web/internal/config"
	"github.com/rootisgod/passgo-web/pkg/multipass"
)

type importedFile struct {
	target, staged, backup string
	installed, backedUp    bool
}

// A bundle stages all files on their destination filesystem before publishing.
// Backups permit rollback if a rename or the final config save fails.
type bundleFiles struct {
	files          []*importedFile
	dirs           []string
	rollbackFailed bool
}

func stageBundleFiles(cfg *config.Config, bundle configBundle) (*bundleFiles, error) {
	batch := &bundleFiles{}
	for _, group := range []struct {
		dir      string
		contents map[string]string
		write    func(string, string, string) error
	}{{cfg.CloudInitDir, bundle.CloudInitTemplates, multipass.WriteCloudInitTemplate}, {cfg.PlaybooksDir, bundle.Playbooks, multipass.WritePlaybook}} {
		if len(group.contents) == 0 {
			continue
		}
		if group.dir == "" {
			batch.cleanup()
			return nil, fmt.Errorf("file directory is not configured")
		}
		if err := os.MkdirAll(group.dir, 0700); err != nil {
			batch.cleanup()
			return nil, err
		}
		dir, err := os.MkdirTemp(group.dir, ".passgo-import-")
		if err != nil {
			batch.cleanup()
			return nil, err
		}
		batch.dirs = append(batch.dirs, dir)
		names := make([]string, 0, len(group.contents))
		for name := range group.contents {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			// Existing filename validators constrain each name to one path component.
			if err := group.write(dir, name, group.contents[name]); err != nil {
				batch.cleanup()
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			staged := filepath.Join(dir, name)
			if err := os.Chmod(staged, 0600); err != nil {
				batch.cleanup()
				return nil, err
			}
			target := filepath.Join(group.dir, name)
			if info, err := os.Lstat(target); err == nil && !info.Mode().IsRegular() {
				batch.cleanup()
				return nil, fmt.Errorf("%s is not a regular file", name)
			} else if err != nil && !os.IsNotExist(err) {
				batch.cleanup()
				return nil, err
			}
			// Separate backup directory avoids collisions with imported filenames.
			backupDir, err := os.MkdirTemp(dir, "backup-")
			if err != nil {
				batch.cleanup()
				return nil, err
			}
			batch.files = append(batch.files, &importedFile{target: target, staged: staged, backup: filepath.Join(backupDir, "original")})
		}
	}
	return batch, nil
}

func (b *bundleFiles) commit() error {
	for _, f := range b.files {
		if err := os.Rename(f.target, f.backup); err == nil {
			f.backedUp = true
		} else if !os.IsNotExist(err) {
			return err
		}
		if err := os.Rename(f.staged, f.target); err != nil {
			return err
		}
		f.installed = true
	}
	return nil
}

func (b *bundleFiles) rollback() error {
	var errs []error
	for i := len(b.files) - 1; i >= 0; i-- {
		f := b.files[i]
		if f.installed {
			if err := os.Remove(f.target); err != nil && !os.IsNotExist(err) {
				errs = append(errs, err)
				continue
			}
			f.installed = false
		}
		if f.backedUp {
			if err := os.Rename(f.backup, f.target); err != nil {
				errs = append(errs, fmt.Errorf("restore %s (backup retained at %s): %w", f.target, f.backup, err))
			} else {
				f.backedUp = false
			}
		}
	}
	b.rollbackFailed = len(errs) > 0
	return errors.Join(errs...)
}

func (b *bundleFiles) cleanup() {
	for _, dir := range b.dirs {
		// If rollback failed, preserve the recoverable original instead of deleting it.
		keep := false
		for _, f := range b.files {
			if f.backedUp && !f.installed && filepath.Dir(f.staged) == dir {
				keep = true
			}
		}
		if !keep && !b.rollbackFailed {
			_ = os.RemoveAll(dir)
		}
	}
}
