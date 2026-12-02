package executor

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/secret"
	"ansible-manager/internal/shared"
)

type storedEvent struct {
	Seq       int64
	TS        string
	Kind      string
	Status    string
	Play      string
	Task      string
	Host      string
	Stdout    string
	EventJSON string
}

type EventSink struct {
	e           *Executor
	jobID       string
	mu          sync.Mutex
	seq         int64
	buffer      []storedEvent
	lastFlush   time.Time
	logFile     *os.File
	logWriter   *bufio.Writer
	eventFile   *os.File
	redactor    *secret.Redactor
	recap       string
	hostSet     map[string]bool
	failed      bool
	unreachable bool
	closed      bool
	done        chan struct{}
}

var controlRe = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)

func newEventSink(e *Executor, jobID, logPath, eventPath string, startSeq int64, red *secret.Redactor) (*EventSink, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return nil, err
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	ef, err := os.OpenFile(eventPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		lf.Close()
		return nil, err
	}
	sink := &EventSink{
		e: e, jobID: jobID, seq: startSeq, lastFlush: time.Now(),
		logFile: lf, logWriter: bufio.NewWriterSize(lf, 64*1024), eventFile: ef,
		redactor: red, hostSet: map[string]bool{}, done: make(chan struct{}),
	}
	go sink.flushLoop()
	return sink, nil
}

func (s *EventSink) flushLoop() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.Flush()
		}
	}
}

func (s *EventSink) SetRedactor(r *secret.Redactor) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.redactor = r
}

func (s *EventSink) Add(raw map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	raw = redactValue(raw, s.redactor).(map[string]any)
	kind, _ := raw["event"].(string)
	eventData, _ := raw["event_data"].(map[string]any)
	status := eventStatus(kind)
	stdout, _ := raw["stdout"].(string)
	stdout = stripANSI(stdout)
	stdout = controlRe.ReplaceAllString(stdout, "")
	play := stringFrom(eventData, "play")
	task := stringFrom(eventData, "task")
	host := stringFrom(eventData, "host")
	if kind == "playbook_on_stats" {
		s.handleStats(eventData)
	}
	js, err := json.Marshal(raw)
	if err != nil {
		js = []byte(`{"event":"ansible-manager.serialization_error"}`)
	}
	if len(js) > 4<<20 {
		raw["stdout"] = shared.Truncate(stdout, 512*1024) + "\n… event data truncated by ansible-manager …"
		js, _ = json.Marshal(raw)
		stdout = shared.Truncate(stdout, 512*1024) + "\n… output truncated in structured event; see raw console log …\n"
	}
	s.seq++
	ev := storedEvent{Seq: s.seq, TS: shared.Now(), Kind: kind, Status: status, Play: play,
		Task: task, Host: host, Stdout: stdout, EventJSON: string(js)}
	s.buffer = append(s.buffer, ev)
	s.eventFile.Write(js)
	s.eventFile.Write([]byte("\n"))
	if stdout != "" {
		s.writeConsole(stdout)
	} else {
		switch kind {
		case "playbook_on_play_start":
			s.writeConsole("PLAY [" + play + "]")
		case "playbook_on_task_start":
			s.writeConsole("TASK [" + task + "]")
		}
	}
	if len(s.buffer) >= 30 || time.Since(s.lastFlush) > 150*time.Millisecond {
		s.flushLocked()
	}
}

func (s *EventSink) AddText(kind, text string) {
	text = stripANSI(text)
	if strings.TrimSpace(text) == "" {
		return
	}
	s.Add(map[string]any{"event": "ansible-manager." + kind, "stdout": text})
}

func (s *EventSink) writeConsole(text string) {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return
	}
	if strings.HasPrefix(text, "[ansible-manager]") {
		s.logWriter.WriteString(text + "\n")
	} else {
		s.logWriter.WriteString(text + "\n")
	}
}

func eventStatus(kind string) string {
	switch {
	case strings.HasSuffix(kind, "runner_on_ok"):
		return "ok"
	case strings.HasSuffix(kind, "runner_on_failed"), strings.HasSuffix(kind, "runner_on_parse_error"):
		return "failed"
	case strings.HasSuffix(kind, "runner_on_skipped"):
		return "skipped"
	case strings.HasSuffix(kind, "runner_on_unreachable"):
		return "unreachable"
	case strings.HasSuffix(kind, "runner_on_failed_ignored"):
		return "ignored"
	case kind == "playbook_on_stats":
		return "stats"
	case strings.HasPrefix(kind, "ansible-manager."):
		return "system"
	}
	return ""
}

func stringFrom(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func (s *EventSink) handleStats(ed map[string]any) {
	if ed == nil {
		return
	}
	js, err := json.Marshal(ed)
	if err == nil {
		s.recap = string(js)
	}
	for _, key := range []string{"ok", "changed", "failures", "skipped", "unreachable", "rescued", "ignored", "dark"} {
		m, _ := ed[key].(map[string]any)
		for host, val := range m {
			s.hostSet[host] = true
			n := 0
			switch t := val.(type) {
			case float64:
				n = int(t)
			case int:
				n = t
			}
			if n > 0 && key == "failures" {
				s.failed = true
			}
			if n > 0 && (key == "unreachable" || key == "dark") {
				s.unreachable = true
			}
		}
	}
}

func (s *EventSink) RecapJSON() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recap
}

func (s *EventSink) HostsJSON(fallback []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.hostSet) == 0 {
		return shared.MustJSON(fallback)
	}
	hosts := make([]string, 0, len(s.hostSet))
	for h := range s.hostSet {
		hosts = append(hosts, h)
	}
	return shared.MustJSON(hosts)
}

func (s *EventSink) Hosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	hosts := make([]string, 0, len(s.hostSet))
	for h := range s.hostSet {
		hosts = append(hosts, h)
	}
	return hosts
}

func (s *EventSink) statsFailed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failed || s.unreachable
}

func (s *EventSink) Flush() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.flushLocked()
}

func (s *EventSink) flushLocked() {
	s.logWriter.Flush()
	s.eventFile.Sync()
	if len(s.buffer) == 0 {
		return
	}
	tx, err := s.e.DB.DB.Begin()
	if err == nil {
		stmt, err := tx.Prepare(`INSERT OR IGNORE INTO job_events(job_id,seq,ts,kind,status,play,task,host,stdout,event_json)
			VALUES(?,?,?,?,?,?,?,?,?,?)`)
		if err == nil {
			for _, ev := range s.buffer {
				_, _ = stmt.Exec(s.jobID, ev.Seq, ev.TS, ev.Kind, ev.Status, ev.Play, ev.Task, ev.Host, ev.Stdout, ev.EventJSON)
			}
			stmt.Close()
			_, _ = tx.Exec(`UPDATE jobs SET last_event_seq=? WHERE id=?`, s.seq, s.jobID)
			if err := tx.Commit(); err != nil {
				s.e.Log.Error("flush job events failed", "job", s.jobID, "error", err)
			} else {
				s.buffer = s.buffer[:0]
			}
		} else {
			_ = tx.Rollback()
		}
	}
	s.lastFlush = time.Now()
}

func (s *EventSink) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.done)
	s.flushLocked()
	s.logWriter.Flush()
	s.logFile.Close()
	s.eventFile.Close()
}

func redactValue(v any, r *secret.Redactor) any {
	if r == nil {
		return v
	}
	switch t := v.(type) {
	case string:
		return r.Redact(t)
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = redactValue(t[i], r)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			out[k] = redactValue(v, r)
		}
		return out
	default:
		return v
	}
}

func statsFailed(s *EventSink) bool { return s.statsFailed() }

func (s *EventSink) String() string {
	return fmt.Sprintf("job %s event sink", s.jobID)
}
