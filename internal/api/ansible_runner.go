package api

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

// ansibleRun tracks a running or completed ansible-playbook execution.
type ansibleRun struct {
	mu          sync.Mutex
	ID          string    `json:"id"`
	Playbook    string    `json:"playbook"`
	VMs         []string  `json:"vms"`
	Status      string    `json:"status"` // "running", "success", "failed"
	ExitCode    int       `json:"exit_code"`
	StartedAt   time.Time `json:"started_at"`
	done        chan struct{}
	ctx         context.Context
	output      []string
	cancel      context.CancelFunc
	actor       string
	outputStart int
	outputBytes int
	updated     chan struct{} // closed to wake all readers, which keep their own cursors
}

const (
	maxAnsibleOutputBytes = 4 << 20
	maxAnsibleOutputLines = 10000
)

func (r *ansibleRun) addLine(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Keep a bounded replay window. Clone so a short final line doesn't pin
	// the rest of a large subprocess output buffer.
	r.output = append(r.output, strings.Clone(line))
	r.outputBytes += len(line)
	for len(r.output) > maxAnsibleOutputLines || r.outputBytes > maxAnsibleOutputBytes {
		r.outputBytes -= len(r.output[0])
		r.output[0] = ""
		r.output = r.output[1:]
		r.outputStart++
	}
	r.notifyLocked()
}

func (r *ansibleRun) notifyLocked() {
	if r.updated != nil {
		close(r.updated)
		r.updated = nil
	}
}

func (r *ansibleRun) finish(exitCode int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ExitCode = exitCode
	if exitCode == 0 {
		r.Status = "success"
	} else {
		r.Status = "failed"
	}
	r.notifyLocked()
	if r.done != nil {
		close(r.done)
	}
}

// readOutput snapshots unread lines and subscribes atomically. A slow HTTP
// client never blocks the process or silently loses bursts of output.
func (r *ansibleRun) readOutput(offset int) (lines []string, next int, updated <-chan struct{}, exitCode int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if offset < r.outputStart {
		lines = append(lines, fmt.Sprintf("[Skipped %d earlier output lines]", r.outputStart-offset))
		offset = r.outputStart
	}
	lines = append(lines, r.output[offset-r.outputStart:]...)
	if r.Status == "running" && r.updated == nil {
		r.updated = make(chan struct{})
	}
	return lines, r.outputStart + len(r.output), r.updated, r.ExitCode
}

// queueEntry represents a pending ansible run waiting to execute.
type queueEntry struct {
	actor    string
	Playbook string   `json:"playbook"`
	VMs      []string `json:"vms"`
}

// ansibleRunner owns admission, preparation and execution. Only one job may be
// preparing or running; every exit path advances the queue.
type ansibleRunner struct {
	mu           sync.Mutex
	current      *ansibleRun
	queue        []queueEntry
	busy, closed bool
	wg           sync.WaitGroup
	prepare      func(context.Context, string, []string) (*exec.Cmd, string, error)
	eventLog     *EventLog
}

func (ar *ansibleRunner) getCurrent() *ansibleRun {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	return ar.current
}

func (ar *ansibleRunner) newRunLocked(entry queueEntry) *ansibleRun {
	ctx, cancel := context.WithCancel(context.Background())
	run := &ansibleRun{
		ID: rand.Text(), Playbook: entry.Playbook, VMs: entry.VMs, actor: entry.actor,
		Status: "running", StartedAt: time.Now(),
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
	}
	ar.current = run
	ar.busy = true
	ar.wg.Add(1)
	return run
}

// submit either reserves a job immediately, queues it, or rejects a busy runner.
func (ar *ansibleRunner) submit(entry queueEntry, allowQueue bool) (string, bool) {
	ar.mu.Lock()
	if ar.closed {
		ar.mu.Unlock()
		return "", false
	}
	entry.VMs = slices.Clone(entry.VMs)
	if ar.busy {
		if allowQueue {
			ar.queue = append(ar.queue, entry)
		}
		ar.mu.Unlock()
		return "", allowQueue
	}
	run := ar.newRunLocked(entry)
	ar.mu.Unlock()
	go ar.execute(run)
	return run.ID, true
}

func (ar *ansibleRunner) execute(run *ansibleRun) {
	defer ar.wg.Done()
	defer ar.advance()
	defer run.cancel()
	exitCode := 1
	defer func() {
		run.finish(exitCode)
		result := "failed"
		if exitCode == 0 {
			result = "success"
		}
		ar.eventLog.EmitEvent("ansible", "run_playbook", run.actor, run.Playbook, result, fmt.Sprintf("vms=%v exit=%d", run.VMs, exitCode))
	}()
	if ar.prepare == nil {
		run.addLine("Ansible runner is not configured")
		return
	}
	cmd, inventory, err := ar.prepare(run.ctx, run.Playbook, run.VMs)
	if inventory != "" {
		defer os.Remove(inventory)
	}
	if err != nil {
		run.addLine("Failed to prepare playbook: " + err.Error())
		return
	}
	if run.ctx.Err() != nil {
		run.addLine("Run cancelled")
		return
	}
	run.addLine("$ ANSIBLE_HOST_KEY_CHECKING=False " + strings.Join(cmd.Args, " "))
	setProcGroup(cmd)
	// prepare creates a CommandContext. Cancellation terminates its child group;
	// WaitDelay also bounds pipe cleanup if an escaped descendant retains a pipe.
	cmd.Cancel = func() error { killProcGroup(cmd); return nil }
	cmd.WaitDelay = 5 * time.Second
	stdout := &ansibleOutputWriter{emit: run.addLine}
	stderr := &ansibleOutputWriter{emit: run.addLine}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err = cmd.Run() // os/exec joins both output copies before returning.
	stdout.flush()
	stderr.flush()
	if err != nil {
		run.addLine("Playbook failed: " + err.Error())
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() != 0 {
			exitCode = cmd.ProcessState.ExitCode()
		}
		return
	}

	exitCode = 0
}

func (ar *ansibleRunner) advance() {
	ar.mu.Lock()
	ar.busy = false
	if ar.closed || len(ar.queue) == 0 {
		ar.mu.Unlock()
		return
	}
	entry := ar.queue[0]
	ar.queue = ar.queue[1:]
	next := ar.newRunLocked(entry)
	ar.mu.Unlock()
	go ar.execute(next)
}

func (ar *ansibleRunner) cancel(id string) bool {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if !ar.busy || ar.current == nil || (id != "" && ar.current.ID != id) {
		return false
	}
	ar.current.cancel()
	return true
}

func (ar *ansibleRunner) clear(id string) bool {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if ar.busy || id != "" && (ar.current == nil || ar.current.ID != id) {
		return false
	}
	ar.current = nil
	return true
}

func (ar *ansibleRunner) enqueue(playbook string, vms []string, actor string) bool {
	_, ok := ar.submit(queueEntry{Playbook: playbook, VMs: vms, actor: actor}, true)
	return ok
}

func (ar *ansibleRunner) getQueue() []queueEntry {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	out := slices.Clone(ar.queue)
	for i := range out {
		out[i].VMs = slices.Clone(out[i].VMs)
	}
	return out
}
func (ar *ansibleRunner) clearQueue() { ar.mu.Lock(); defer ar.mu.Unlock(); ar.queue = nil }
func (ar *ansibleRunner) shutdown() {
	ar.mu.Lock()
	ar.closed = true
	ar.queue = nil
	if ar.busy && ar.current != nil {
		ar.current.cancel()
	}
	ar.mu.Unlock()
	ar.wg.Wait()
}

// Each stream has its own writer. Long unterminated lines are emitted in bounded
// chunks so output never blocks pipe draining or grows an unbounded line buffer.
type ansibleOutputWriter struct {
	pending string
	emit    func(string)
}

func (w *ansibleOutputWriter) Write(p []byte) (int, error) {
	w.pending += string(p)
	for {
		line, rest, ok := strings.Cut(w.pending, "\n")
		if !ok {
			break
		}
		w.emit(strings.TrimSuffix(line, "\r"))
		w.pending = rest
	}
	if len(w.pending) >= 1<<20 {
		w.flush()
	}
	return len(p), nil
}
func (w *ansibleOutputWriter) flush() {
	if w.pending != "" {
		w.emit(w.pending)
		w.pending = ""
	}
}
