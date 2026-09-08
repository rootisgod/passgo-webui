package api

import (
	"context"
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
	mu        sync.Mutex
	Playbook  string    `json:"playbook"`
	VMs       []string  `json:"vms"`
	Status    string    `json:"status"` // "running", "success", "failed"
	ExitCode  int       `json:"exit_code"`
	StartedAt time.Time `json:"started_at"`
	done      chan struct{}
	ctx       context.Context
	output    []string
	cancel    context.CancelFunc
	// subscribers get notified of new output lines
	subs []chan string
}

func (r *ansibleRun) addLine(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.output = append(r.output, line)
	for _, ch := range r.subs {
		select {
		case ch <- line:
		default:
		}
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
	// Close all subscriber channels
	for _, ch := range r.subs {
		close(ch)
	}
	r.subs = nil
	if r.done != nil {
		close(r.done)
	}
}

// subscribe returns a channel that receives new output lines, plus the current buffered output.
func (r *ansibleRun) subscribe() ([]string, chan string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot := make([]string, len(r.output))
	copy(snapshot, r.output)
	if r.Status != "running" {
		return snapshot, nil
	}
	ch := make(chan string, 256)
	r.subs = append(r.subs, ch)
	return snapshot, ch
}

func (r *ansibleRun) unsubscribe(ch chan string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, s := range r.subs {
		if s == ch {
			r.subs = append(r.subs[:i], r.subs[i+1:]...)
			break
		}
	}
}

// queueEntry represents a pending ansible run waiting to execute.
type queueEntry struct {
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
	run := &ansibleRun{Playbook: entry.Playbook, VMs: slices.Clone(entry.VMs), Status: "running", StartedAt: time.Now(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	ar.current = run
	ar.busy = true
	ar.wg.Add(1)
	return run
}

// submit either reserves a job immediately, queues it, or rejects a busy runner.
func (ar *ansibleRunner) submit(playbook string, vms []string, allowQueue bool) bool {
	ar.mu.Lock()
	if ar.closed {
		ar.mu.Unlock()
		return false
	}
	entry := queueEntry{Playbook: playbook, VMs: slices.Clone(vms)}
	if ar.busy {
		if allowQueue {
			ar.queue = append(ar.queue, entry)
		}
		ar.mu.Unlock()
		return allowQueue
	}
	run := ar.newRunLocked(entry)
	ar.mu.Unlock()
	go ar.execute(run)
	return true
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
		ar.eventLog.EmitEvent("ansible", "run_playbook", "user", run.Playbook, result, fmt.Sprintf("vms=%v exit=%d", run.VMs, exitCode))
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
		if cmd.ProcessState != nil {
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

func (ar *ansibleRunner) cancel() bool {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if !ar.busy || ar.current == nil {
		return false
	}
	ar.current.cancel()
	return true
}

func (ar *ansibleRunner) clear() {
	ar.mu.Lock()
	defer ar.mu.Unlock()
	if !ar.busy {
		ar.current = nil
	}
}

func (ar *ansibleRunner) enqueue(playbook string, vms []string) { ar.submit(playbook, vms, true) }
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
