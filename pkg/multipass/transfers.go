package multipass

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

// TransferFromVM streams a file from the VM to the provided writer.
func (c *Client) TransferFromVM(vmName, remotePath string, w io.Writer) error {
	if err := ValidateVMName(vmName); err != nil {
		return err
	}
	src := vmName + ":" + remotePath
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "multipass", "transfer", src, "-")
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	c.logger.Debug("exec", "cmd", "multipass transfer "+src+" -")
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("transfer from VM: %w\n%s", err, errMsg)
	}
	return nil
}

// TransferToVM streams data from the reader to a file in the VM.
func (c *Client) TransferToVM(vmName, remotePath string, r io.Reader) error {
	if err := ValidateVMName(vmName); err != nil {
		return err
	}
	dst := vmName + ":" + remotePath
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "multipass", "transfer", "-", dst)
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdin = r
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	c.logger.Debug("exec", "cmd", "multipass transfer - "+dst)
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		return fmt.Errorf("transfer to VM: %w\n%s", err, errMsg)
	}
	return nil
}
