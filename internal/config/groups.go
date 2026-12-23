package config

import (
	"fmt"
	"slices"

	"github.com/rootisgod/passgo-web/pkg/multipass"
)

// Group names are display labels, unlike the VM names passed to Multipass.
func (c *Config) AddGroup(name string) error {
	if name == "" {
		return fmt.Errorf("name is required")
	}
	if slices.Contains(c.Groups, name) {
		return fmt.Errorf("group %w", ErrAlreadyExists)
	}
	c.Groups = append(c.Groups, name)
	return nil
}

func (c *Config) RenameGroup(oldName, name string) error {
	if name == "" {
		return fmt.Errorf("name is required")
	}
	idx := slices.Index(c.Groups, oldName)
	if idx < 0 {
		return fmt.Errorf("group %w", ErrNotFound)
	}
	if name != oldName && slices.Contains(c.Groups, name) {
		return fmt.Errorf("group %w", ErrAlreadyExists)
	}
	c.Groups[idx] = name
	for vm, group := range c.VMGroups {
		if group == oldName {
			c.VMGroups[vm] = name
		}
	}
	for i := range c.Profiles {
		if c.Profiles[i].Group == oldName {
			c.Profiles[i].Group = name
		}
	}
	for i := range c.Schedules {
		if c.Schedules[i].Group == oldName {
			c.Schedules[i].Group = name
		}
	}
	return nil
}

func (c *Config) DeleteGroup(name string) error {
	idx := slices.Index(c.Groups, name)
	if idx < 0 {
		return fmt.Errorf("group %w", ErrNotFound)
	}
	c.Groups = slices.Delete(c.Groups, idx, idx+1)
	for vm, group := range c.VMGroups {
		if group == name {
			delete(c.VMGroups, vm)
		}
	}
	for i := range c.Profiles {
		if c.Profiles[i].Group == name {
			c.Profiles[i].Group = ""
		}
	}
	for i := range c.Schedules {
		if c.Schedules[i].Group == name {
			// Keep the target for editing. Reusing the name must not
			// automatically run an old schedule on different machines.
			c.Schedules[i].Enabled = false
		}
	}
	return nil
}

func (c *Config) AssignVMGroup(vm, group string) error {
	if err := multipass.ValidateVMName(vm); err != nil {
		return err
	}
	if group == "" {
		delete(c.VMGroups, vm)
		return nil
	}
	if !slices.Contains(c.Groups, group) {
		return fmt.Errorf("group %w", ErrNotFound)
	}
	if c.VMGroups == nil {
		c.VMGroups = make(map[string]string)
	}
	c.VMGroups[vm] = group
	return nil
}

func (c *Config) ReorderGroups(groups []string) error {
	// A stale browser must not drop newly created groups or resurrect deleted ones.
	remaining := make(map[string]bool, len(c.Groups))
	for _, g := range c.Groups {
		remaining[g] = true
	}
	for _, g := range groups {
		if !remaining[g] {
			return fmt.Errorf("unknown or duplicate group %q", g)
		}
		delete(remaining, g)
	}
	if groups == nil || len(remaining) != 0 {
		return fmt.Errorf("provide every existing group exactly once")
	}
	c.Groups = slices.Clone(groups)
	return nil
}
