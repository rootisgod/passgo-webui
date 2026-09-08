package multipass

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"time"
)

// CommandRunner executes a multipass CLI command and returns stdout.
type CommandRunner func(args ...string) (string, error)

// Client wraps the multipass CLI.
type Client struct {
	logger       *slog.Logger
	run          CommandRunner
	customRunner bool
	ctx          context.Context
}

// NewClient creates a Client that calls the real multipass binary.
func NewClient(logger *slog.Logger) *Client {
	c := &Client{logger: logger, ctx: context.Background()}
	c.run = c.defaultRunner
	return c
}

// NewClientWithRunner creates a Client with a custom command runner (for testing).
func NewClientWithRunner(logger *slog.Logger, runner CommandRunner) *Client {
	return &Client{logger: logger, run: runner, customRunner: true, ctx: context.Background()}
}

func (c *Client) defaultRunner(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(c.ctx, commandTimeout(args))
	defer cancel()
	cmd := exec.CommandContext(ctx, "multipass", args...)
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	c.logger.Debug("exec", "cmd", "multipass "+strings.Join(args, " "))
	err := cmd.Run()
	if err != nil {
		errMsg := strings.TrimSpace(stderr.String())
		c.logger.Error("exec failed", "cmd", "multipass "+strings.Join(args, " "), "err", err, "stderr", errMsg)
		return "", fmt.Errorf("command failed: %w\nStderr: %s", err, errMsg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// runWithContext executes a multipass command with a context for cancellation/timeout.
func (c *Client) runWithContext(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "multipass", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	c.logger.Debug("exec", "cmd", "multipass "+strings.Join(args, " "))
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("command timed out after deadline exceeded")
		}
		errMsg := strings.TrimSpace(stderr.String())
		c.logger.Error("exec failed", "cmd", "multipass "+strings.Join(args, " "), "err", err, "stderr", errMsg)
		return "", fmt.Errorf("command failed: %w\nStderr: %s", err, errMsg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// runStreamingContext executes a multipass command, streaming stdout lines to a callback.
// Returns the full combined output and any error.
func (c *Client) runStreamingContext(ctx context.Context, onLine func(string), args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "multipass", args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("stdout pipe: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	c.logger.Debug("exec-stream", "cmd", "multipass "+strings.Join(args, " "))

	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("start command: %w", err)
	}

	var output strings.Builder
	scanner := bufio.NewScanner(io.LimitReader(stdout, 10*1024*1024)) // 10MB safety limit
	for scanner.Scan() {
		line := scanner.Text()
		output.WriteString(line + "\n")
		if onLine != nil {
			onLine(line)
		}
	}

	err = cmd.Wait()
	if err != nil {
		if ctx.Err() != nil {
			return output.String(), fmt.Errorf("command timed out after deadline exceeded")
		}
		errMsg := strings.TrimSpace(stderr.String())
		c.logger.Error("exec failed", "cmd", "multipass "+strings.Join(args, " "), "err", err, "stderr", errMsg)
		return output.String(), fmt.Errorf("command failed: %w\nStderr: %s", err, errMsg)
	}
	return strings.TrimSpace(output.String()), nil
}

// RandomVMName generates a name like "VM-a1b2".
func RandomVMName() string {
	const charset = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, VMNameRandomLength)
	if _, err := rand.Read(b); err != nil {
		return VMNamePrefix + "0000"
	}
	for i := range b {
		b[i] = charset[int(b[i])%len(charset)]
	}
	return VMNamePrefix + string(b)
}

// WithContext returns an independent client bound to a request or job lifetime.
func (c *Client) WithContext(ctx context.Context) *Client {
	out := *c
	out.ctx = ctx
	if !out.customRunner {
		out.run = out.defaultRunner
	}
	return &out
}

func commandTimeout(args []string) time.Duration {
	if len(args) > 0 {
		switch args[0] {
		case "launch", "clone", "start", "stop", "restore":
			return 15 * time.Minute
		}
	}
	return 30 * time.Second
}
