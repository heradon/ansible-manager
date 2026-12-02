// Package tasks provides short-lived in-process progress reporting for
// administrative operations such as Python downloads and environment builds.
// Execution jobs use the persistent job/event tables instead.
package tasks

import (
	"sync"
	"time"

	"ansible-manager/internal/shared"
)

type Status string

const (
	Running   Status = "running"
	Succeeded Status = "success"
	Failed    Status = "failed"
)

type Event struct {
	Seq       int    `json:"seq"`
	Timestamp string `json:"timestamp"`
	Message   string `json:"message"`
	Progress  int    `json:"progress"` // -1 when unknown
}

type Task struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	Title      string         `json:"title"`
	Status     Status         `json:"status"`
	Step       string         `json:"step"`
	Progress   int            `json:"progress"`
	Result     map[string]any `json:"result,omitempty"`
	Error      string         `json:"error,omitempty"`
	CreatedAt  string         `json:"created_at"`
	FinishedAt string         `json:"finished_at,omitempty"`
	Events     []Event        `json:"events,omitempty"`
}

type Manager struct {
	mu    sync.RWMutex
	tasks map[string]*Task
	subs  map[string]map[chan Event]struct{}
	done  map[string]chan struct{}
}

func NewManager() *Manager {
	return &Manager{
		tasks: map[string]*Task{},
		subs:  map[string]map[chan Event]struct{}{},
		done:  map[string]chan struct{}{},
	}
}

// Start creates a task with an initial event.
func (m *Manager) Start(kind, title string) *Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := &Task{
		ID:        shared.NewID(),
		Kind:      kind,
		Title:     title,
		Status:    Running,
		Progress:  -1,
		Step:      "Starting",
		CreatedAt: shared.Now(),
	}
	t.Events = append(t.Events, Event{Seq: 1, Timestamp: shared.Now(), Message: title, Progress: -1})
	m.tasks[t.ID] = t
	m.done[t.ID] = make(chan struct{})
	return t
}

// Get returns a copy of a task.
func (m *Manager) Get(id string) (Task, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[id]
	if !ok {
		return Task{}, false
	}
	copyTask := *t
	copyTask.Events = append([]Event(nil), t.Events...)
	copyTask.Result = cloneMap(t.Result)
	return copyTask, true
}

func cloneMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Update appends an informational event.
func (m *Manager) Update(id, message string, progress int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok || t.Status != Running {
		return
	}
	if message != "" {
		t.Step = message
	}
	if progress >= 0 {
		t.Progress = progress
	}
	ev := Event{Seq: len(t.Events) + 1, Timestamp: shared.Now(), Message: message, Progress: t.Progress}
	t.Events = append(t.Events, ev)
	m.broadcastLocked(id, ev)
}

// Finish completes a task.
func (m *Manager) Finish(id string, result map[string]any, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tasks[id]
	if !ok || t.Status != Running {
		return
	}
	t.FinishedAt = shared.Now()
	t.Result = result
	msg := "Completed"
	if err != nil {
		t.Status = Failed
		t.Error = err.Error()
		msg = "Failed: " + err.Error()
	} else {
		t.Status = Succeeded
		t.Progress = 100
	}
	t.Step = msg
	ev := Event{Seq: len(t.Events) + 1, Timestamp: t.FinishedAt, Message: msg, Progress: t.Progress}
	t.Events = append(t.Events, ev)
	m.broadcastLocked(id, ev)
	if ch, exists := m.done[id]; exists {
		close(ch)
		delete(m.done, id)
	}
}

func (m *Manager) broadcastLocked(id string, ev Event) {
	for ch := range m.subs[id] {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Subscribe returns historical events and a channel for future events. The
// done channel is closed when the task finishes.
func (m *Manager) Subscribe(id string) (history []Event, ch <-chan Event, done <-chan struct{}, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, found := m.tasks[id]
	if !found {
		return nil, nil, nil, false
	}
	history = append([]Event(nil), t.Events...)
	c := make(chan Event, 32)
	if m.subs[id] == nil {
		m.subs[id] = map[chan Event]struct{}{}
	}
	m.subs[id][c] = struct{}{}
	if t.Status != Running {
		closed := make(chan struct{})
		close(closed)
		return history, c, closed, true
	}
	done, exists := m.done[id]
	if !exists {
		done = make(chan struct{})
	}
	return history, c, done, true
}

func (m *Manager) Unsubscribe(id string, ch <-chan Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for c := range m.subs[id] {
		if (<-chan Event)(c) == ch {
			delete(m.subs[id], c)
			close(c)
			break
		}
	}
	if len(m.subs[id]) == 0 {
		delete(m.subs, id)
	}
}

// Prune removes completed tasks older than maxAge.
func (m *Manager) Prune(maxAge time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cutoff := time.Now().Add(-maxAge)
	for id, t := range m.tasks {
		if t.Status == Running {
			continue
		}
		finished, err := time.Parse(time.RFC3339Nano, t.FinishedAt)
		if err == nil && finished.Before(cutoff) {
			delete(m.tasks, id)
			delete(m.subs, id)
			delete(m.done, id)
		}
	}
}
