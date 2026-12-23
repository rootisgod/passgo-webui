package api

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	if _, ok := ar.submit(queueEntry{Playbook: "output.yml", actor: "user"}, false); !ok {
		t.Fatal("submit rejected")
	}
	run := ar.getCurrent()
	select {
	case <-run.done:
	case <-time.After(10 * time.Second):
		t.Fatal("process did not complete")
	}
	lines, _, _, _ := run.readOutput(0)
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
	ar.enqueue("first", nil, "scheduler")
	<-started
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); ar.enqueue("queued", nil, "scheduler") }()
	}
	wg.Wait()
	if _, ok := ar.submit(queueEntry{Playbook: "manual", actor: "user"}, false); ok {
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

func TestAnsibleQueuePreservesInitiator(t *testing.T) {
	s := newRegressionServer(t)
	log, err := NewEventLog(filepath.Join(t.TempDir(), "events.jsonl"), s.logger)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	blocked := make(chan struct{})
	release := sync.OnceFunc(func() { close(blocked) })
	ar := &ansibleRunner{eventLog: log, prepare: func(ctx context.Context, _ string, _ []string) (*exec.Cmd, string, error) {
		select {
		case <-blocked:
		case <-ctx.Done():
		}
		return nil, "", fmt.Errorf("expected preparation failure")
	}}
	defer ar.shutdown()
	defer release()
	if _, ok := ar.submit(queueEntry{Playbook: "first.yml", actor: "user"}, false); !ok {
		t.Fatal("first job failed")
	}
	if !ar.enqueue("next.yml", []string{"vm1"}, "scheduler") || len(ar.getQueue()) != 1 {
		t.Fatal("second job was not queued")
	}
	release()
	ar.wg.Wait()
	events := log.Query(QueryOpts{}).Events
	if len(events) != 2 || events[0].Resource != "next.yml" || events[0].Actor != "scheduler" || events[1].Actor != "user" {
		t.Fatalf("incorrect playbook audit attribution: %+v", events)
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
	ar.submit(queueEntry{Playbook: "missing", actor: "user"}, false)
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

func TestAnsibleReplayCursorsSurviveBurstsAndWindowRollover(t *testing.T) {
	run := &ansibleRun{Status: "running"}
	_, offset, waiting, _ := run.readOutput(0)
	for i := 0; i < 1000; i++ {
		run.addLine(fmt.Sprint(i))
	}
	select {
	case <-waiting:
	default:
		t.Fatal("stream reader missed update")
	}
	lines, offset, waiting, _ := run.readOutput(offset)
	if len(lines) != 1000 || lines[999] != "999" {
		t.Fatalf("lost burst, got %d lines", len(lines))
	}
	for i := 0; i < maxAnsibleOutputLines+1; i++ {
		run.addLine("")
	}
	select {
	case <-waiting:
	default:
		t.Fatal("stream reader was not notified after resubscribing")
	}
	run.finish(0)
	lines, offset, waiting, code := run.readOutput(offset)
	if waiting != nil || code != 0 || len(lines) != maxAnsibleOutputLines+1 || !strings.Contains(lines[0], "Skipped 1 ") {
		t.Fatalf("incorrect rollover: count=%d, first=%q", len(lines), lines[0])
	}
	lines, _, _, _ = run.readOutput(offset)
	if len(lines) != 0 {
		t.Fatal("replayed already delivered lines")
	}

	run = &ansibleRun{Status: "running"}
	for i := 0; i < 5; i++ {
		run.addLine(strings.Repeat("x", 1<<20))
	}
	if run.outputBytes > maxAnsibleOutputBytes || run.outputStart != 1 {
		t.Fatal("byte cap not enforced")
	}
}
