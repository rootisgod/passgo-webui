package multipass

import (
	"context"
	"fmt"
	"io"
)

// TransferFromVM streams a file from the VM to the provided writer.
func (c *Client) TransferFromVM(vmName, remotePath string, w io.Writer) error {
	if err := ValidateVMName(vmName); err != nil {
		return err
	}
	return c.transfer(nil, w, vmName+":"+remotePath, "-")
}

// TransferToVM streams data from the reader to a file in the VM.
func (c *Client) TransferToVM(vmName, remotePath string, r io.Reader) error {
	if err := ValidateVMName(vmName); err != nil {
		return err
	}
	return c.transfer(r, nil, "-", vmName+":"+remotePath)
}

func (c *Client) transfer(in io.Reader, out io.Writer, source, dest string) error {
	args := []string{"transfer", source, dest}
	ctx, cancel := context.WithTimeout(c.ctx, commandTimeout(args))
	defer cancel()
	if err := c.runCommand(ctx, in, out, args...); err != nil {
		return fmt.Errorf("file transfer: %w", err)
	}
	return nil
}
