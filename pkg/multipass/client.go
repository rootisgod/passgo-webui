package multipass

import (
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

// Client wraps the multipass CLI. All subprocesses, including transfers and
// streaming exec, share the runner and lifetime of the client.
type Client struct {
	logger *slog.Logger
	runner CommandRunner
	ctx    context.Context
}

func NewClient(logger *slog.Logger) *Client {
	return &Client{logger: logger, ctx: context.Background()}
}

// NewClientWithRunner creates a client with an injected command runner.
func NewClientWithRunner(logger *slog.Logger, runner CommandRunner) *Client {
	if runner == nil {
		runner = func(...string) (string, error) { return "", fmt.Errorf("no command runner configured") }
	}
	return &Client{logger: logger, runner: runner, ctx: context.Background()}
}

func (c *Client) run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(c.ctx, commandTimeout(args))
	defer cancel()
	return c.runStreamingContext(ctx, nil, args...)
}

const maxCommandOutput = 10 << 20

// commandOutput bounds retained data while continuing to drain the pipe.
// Returning early from a scanner can leave a child blocked on a full pipe
// while Wait waits for that same child to exit.
type commandOutput struct {
	data      bytes.Buffer
	limit     int
	overflow  bool
	onLine    func(string)
	lineStart int
}

func (out *commandOutput) Write(p []byte) (int, error) {
	total := len(p)
	offset := out.data.Len()
	if total > out.limit-offset {
		out.overflow = true
		p = p[:out.limit-offset]
	}
	out.data.Write(p)
	if out.onLine != nil {
		// Only scan newly arrived bytes, even for a very long line.
		for i, b := range p {
			if b == '\n' {
				out.emit(offset + i)
				out.lineStart = offset + i + 1
			}
		}
	}
	return total, nil
}

func (out *commandOutput) emit(end int) {
	line := out.data.Bytes()[out.lineStart:end]
	out.onLine(string(bytes.TrimSuffix(line, []byte{'\r'})))
}

func (c *Client) runStreamingContext(ctx context.Context, onLine func(string), args ...string) (string, error) {
	stdout := commandOutput{limit: maxCommandOutput, onLine: onLine}
	err := c.runCommand(ctx, nil, &stdout, args...)
	if onLine != nil && !stdout.overflow && stdout.lineStart < stdout.data.Len() {
		stdout.emit(stdout.data.Len())
	}
	if err == nil && stdout.overflow {
		err = fmt.Errorf("command output exceeds 10 MiB")
	}
	return strings.TrimSpace(stdout.data.String()), err
}

// runCommand streams binary transfers unchanged. Only text commands use
// commandOutput for stdout. Never log full argv or guest error output.
func (c *Client) runCommand(ctx context.Context, stdin io.Reader, stdout io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.runner != nil {
		if stdin != nil {
			if _, err := io.Copy(io.Discard, stdin); err != nil {
				return err
			}
		}
		result, err := c.runner(args...)
		if result != "" && stdout != nil {
			if _, writeErr := io.WriteString(stdout, result); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	cmd := exec.CommandContext(ctx, "multipass", args...)
	cmd.WaitDelay = 5 * time.Second
	stderr := commandOutput{limit: 64 << 10}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, &stderr
	c.logger.Debug("running multipass", "operation", args[0])
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.logger.Error("multipass failed", "operation", args[0], "err", err)
		msg := strings.TrimSpace(stderr.data.String())
		if stderr.overflow {
			msg += " [truncated]"
		}
		if msg == "" {
			return fmt.Errorf("command failed: %w", err)
		}
		return fmt.Errorf("command failed: %w\nStderr: %s", err, msg)
	}
	return nil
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
	return &out
}

func commandTimeout(args []string) time.Duration {
	if len(args) > 0 {
		switch args[0] {
		case "launch", "clone", "transfer", "start", "stop", "restore":
			return 15 * time.Minute
		}
	}
	return 30 * time.Second
}
