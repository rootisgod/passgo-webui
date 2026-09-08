package api

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAnsibleOutputHelper(t *testing.T) {
	if os.Getenv("PASSGO_ANSIBLE_TEST_HELPER") != "1" {
		return
	}
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(os.Stdout, "stdout-%d\n", i)
		fmt.Fprintf(os.Stderr, "stderr-%d\n", i)
	}
	os.Exit(0)
}

func ansibleHelper(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAnsibleOutputHelper$")
	cmd.Env = append(os.Environ(), "PASSGO_ANSIBLE_TEST_HELPER=1")
	return cmd
}

func TestAnsibleDrainsBothStreams(t *testing.T) {
	ar := &ansibleRunner{prepare: func(ctx context.Context, _ string, _ []string) (*exec.Cmd, string, error) {
		return ansibleHelper(ctx), "", nil
	}}
	defer ar.shutdown()
	if !ar.submit("output.yml", nil, false) {
		t.Fatal("submit rejected")
	}
	run := ar.getCurrent()
	select {
	case <-run.done:
	case <-time.After(10 * time.Second):
		t.Fatal("process did not complete")
	}
	lines, _ := run.subscribe()
	stdout, stderr := 0, 0
	for _, line := range lines {
		if strings.HasPrefix(line, "stdout-") {
			stdout++
		}
		if strings.HasPrefix(line, "stderr-") {
			stderr++
		}
	}
	if stdout != 2000 || stderr != 2000 {
		t.Fatalf("lost output: stdout=%d stderr=%d", stdout, stderr)
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.Status != "success" {
		t.Fatalf("status=%s output=%v", run.Status, lines)
	}
}

func TestAnsibleAdmissionAndPreparationFailureAdvanceQueue(t *testing.T) {
	started := make(chan string, 10)
	release := make(chan struct{})
	ar := &ansibleRunner{prepare: func(ctx context.Context, p string, _ []string) (*exec.Cmd, string, error) {
		started <- p
		if p == "first" {
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, "", fmt.Errorf("preparation failed")
		}
		return ansibleHelper(ctx), "", nil
	}}
	defer ar.shutdown()
	ar.enqueue("first", nil)
	<-started
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); ar.enqueue("queued", nil) }()
	}
	wg.Wait()
	if ar.submit("manual", nil, false) {
		close(release)
		t.Fatal("accepted manual run while preparing")
	}
	if len(ar.getQueue()) != 4 {
		close(release)
		t.Fatal("jobs were not queued")
	}
	close(release)
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			t.Fatal("queue stalled after preparation failure")
		}
	}
}

func TestAnsibleStartFailureCleansInventory(t *testing.T) {
	dir := t.TempDir()
	inventory := dir + "/inventory.yml"
	if err := os.WriteFile(inventory, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	ar := &ansibleRunner{prepare: func(ctx context.Context, _ string, _ []string) (*exec.Cmd, string, error) {
		return exec.CommandContext(ctx, dir+"/missing"), inventory, nil
	}}
	ar.submit("missing", nil, false)
	run := ar.getCurrent()
	select {
	case <-run.done:
	case <-time.After(time.Second):
		t.Fatal("start failure did not finish")
	}
	ar.shutdown()
	if _, err := os.Stat(inventory); !os.IsNotExist(err) {
		t.Fatalf("inventory left behind: %v", err)
	}
}

func TestAnsibleWriterBoundsLongLines(t *testing.T) {
	count := 0
	w := &ansibleOutputWriter{emit: func(s string) { count += len(s) }}
	if _, err := io.Copy(w, strings.NewReader(strings.Repeat("x", 2<<20))); err != nil {
		t.Fatal(err)
	}
	w.flush()
	if count != 2<<20 {
		t.Fatalf("lost long output: %d", count)
	}
}
