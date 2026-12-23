package multipass

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestContextExecUsesInjectedRunnerAndCancelsBeforeDispatch(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var calls int
	c := NewClientWithRunner(discardLogger(), func(args ...string) (string, error) { calls++; return "hello", nil })
	got, err := c.ExecInVMWithContext(t.Context(), "vm", []string{"hostname"})
	if err != nil || got != "hello" {
		t.Errorf("context exec returned %q, %v", got, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = c.ExecInVMStreaming(ctx, "vm", []string{"hostname"}, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("calls=%d, error=%v", calls, err)
	}
}

func TestStreamLongLinesAndUnterminatedOutput(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	long := strings.Repeat("x", 128<<10)
	c := NewClientWithRunner(discardLogger(), func(...string) (string, error) { return "first\r\n\n" + long + "\nlast", nil })
	var lines []string
	result, err := c.ExecInVMStreaming(t.Context(), "vm", []string{"cmd"}, func(s string) { lines = append(lines, s) })
	if err != nil || !reflect.DeepEqual(lines, []string{"first", "", long, "last"}) || !strings.HasSuffix(result, "\nlast") {
		t.Fatalf("got %d lines, result size %d, error %v", len(lines), len(result), err)
	}
}

func TestStreamingLimitDoesNotReportTruncatedSuccess(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	c := NewClientWithRunner(discardLogger(), func(...string) (string, error) { return strings.Repeat("x", (10<<20)+1), nil })
	out, err := c.ExecInVMStreaming(t.Context(), "vm", []string{"cmd"}, nil)
	if err == nil || !strings.Contains(err.Error(), "10 MiB") || len(out) > 10<<20 {
		t.Fatalf("output length %d, err %v", len(out), err)
	}
}

func TestTransferUsesInjectedRunner(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	failure := errors.New("simulated transfer failure")
	runner, calls := errRunner(failure)
	c := NewClientWithRunner(discardLogger(), runner)
	err := c.TransferToVM("vm", "/tmp/two  spaces.txt", strings.NewReader("contents"))
	if !errors.Is(err, failure) || !reflect.DeepEqual(*calls, [][]string{{"transfer", "-", "vm:/tmp/two  spaces.txt"}}) {
		t.Fatalf("calls=%v err=%v", *calls, err)
	}
}

func TestCommandOutputDrainsAcrossWrites(t *testing.T) {
	var lines []string
	out := commandOutput{limit: 8, onLine: func(line string) { lines = append(lines, line) }}
	for _, chunk := range []string{"a\r", "\nb", "c\n", "very long", "more bytes"} {
		n, err := out.Write([]byte(chunk))
		if err != nil || n != len(chunk) {
			t.Fatalf("only accepted %d of %d: %v", n, len(chunk), err)
		}
	}
	if !out.overflow || out.data.Len() != 8 || !reflect.DeepEqual(lines, []string{"a", "bc"}) {
		t.Fatalf("invalid retained output %q lines %v", out.data.String(), lines)
	}
}
