// Package scheduler implements the persistent cron scheduler for job
// templates, including missed-run protection and optional failure retries.
package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"ansible-manager/internal/config"
	"ansible-manager/internal/cron"
	"ansible-manager/internal/executor"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
)

type Schedule struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	TemplateID       string         `json:"template_id"`
	TemplateName     string         `json:"template_name"`
	CreatedBy        string         `json:"created_by"`
	CreatedByName    string         `json:"created_by_name"`
	Enabled          bool           `json:"enabled"`
	ScheduleType     string         `json:"schedule_type"`
	Cron             string         `json:"cron"`
	Timezone         string         `json:"timezone"`
	RunAt            string         `json:"run_at,omitempty"`
	NextRunAt        string         `json:"next_run_at,omitempty"`
	LastRunAt        string         `json:"last_run_at,omitempty"`
	LastStatus       string         `json:"last_status,omitempty"`
	RetryEnabled     bool           `json:"retry_enabled"`
	RetryMax         int            `json:"retry_max"`
	RetryWaitSeconds int            `json:"retry_wait_seconds"`
	RetryCount       int            `json:"retry_count"`
	FailureCount     int            `json:"failure_count"`
	RetryPendingAt   string         `json:"retry_pending_at,omitempty"`
	ParamsJSON       string         `json:"-"`
	OptionsJSON      string         `json:"-"`
	Params           map[string]any `json:"params"`
	Options          map[string]any `json:"options"`
	CreatedAt        string         `json:"created_at"`
	UpdatedAt        string         `json:"updated_at"`
}

type Scheduler struct {
	DB      *store.Store
	Cfg     *config.Config
	Log     *slog.Logger
	Enqueue func(ctx context.Context, s Schedule) (string, error)
	Notify  func(ctx context.Context, event, title, body, link string)

	mu        sync.Mutex
	stop      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func New(db *store.Store, cfg *config.Config, log *slog.Logger) *Scheduler {
	return &Scheduler{DB: db, Cfg: cfg, Log: log, stop: make(chan struct{})}
}

func (s *Scheduler) Start(ctx context.Context) error {
	s.wg.Add(1)
	go s.loop(ctx)
	return nil
}

func (s *Scheduler) Stop() {
	s.closeOnce.Do(func() { close(s.stop) })
	s.wg.Wait()
}

func (s *Scheduler) loop(ctx context.Context) {
	defer s.wg.Done()
	// Small delay lets HTTP and executor start before schedules fire.
	timer := time.NewTimer(2 * time.Second)
	select {
	case <-ctx.Done():
		timer.Stop()
		return
	case <-s.stop:
		timer.Stop()
		return
	case <-timer.C:
	}
	s.tick(ctx)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ticker.C:
			s.tick(ctx)
		}
	}
}

func scanSchedule(row interface{ Scan(...any) error }) (Schedule, error) {
	var s Schedule
	var enabled, retryEnabled int
	err := row.Scan(&s.ID, &s.Name, &s.TemplateID, &s.TemplateName, &s.CreatedBy, &s.CreatedByName, &enabled,
		&s.ScheduleType, &s.Cron, &s.Timezone, &s.RunAt, &s.NextRunAt, &s.LastRunAt, &s.LastStatus,
		&retryEnabled, &s.RetryMax, &s.RetryWaitSeconds, &s.RetryCount, &s.FailureCount, &s.RetryPendingAt,
		&s.ParamsJSON, &s.OptionsJSON, &s.CreatedAt, &s.UpdatedAt)
	s.Enabled = enabled == 1
	s.RetryEnabled = retryEnabled == 1
	s.Params = map[string]any{}
	s.Options = map[string]any{}
	if err == nil {
		_ = shared.DecodeJSON(s.ParamsJSON, &s.Params)
		_ = shared.DecodeJSON(s.OptionsJSON, &s.Options)
	}
	return s, err
}

const scheduleSelect = `SELECT s.id,s.name,s.template_id,COALESCE(t.name,''),COALESCE(s.created_by,''),COALESCE(u.username,''),
	s.enabled,s.schedule_type,s.cron,s.timezone,s.run_at,s.next_run_at,COALESCE(s.last_run_at,''),s.last_status,
	s.retry_enabled,s.retry_max,s.retry_wait_seconds,s.retry_count,s.failure_count,s.retry_pending_at,
	s.params_json,s.options_json,s.created_at,s.updated_at
	FROM schedules s LEFT JOIN job_templates t ON t.id=s.template_id LEFT JOIN users u ON u.id=s.created_by`

func Load(ctx context.Context, db *store.Store, id string) (Schedule, error) {
	row := db.DB.QueryRowContext(ctx, scheduleSelect+` WHERE s.id=?`, id)
	s, err := scanSchedule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return s, errors.New("schedule not found")
	}
	return s, err
}

func List(ctx context.Context, db *store.Store, where string, args ...any) ([]Schedule, error) {
	query := scheduleSelect
	if where != "" {
		query += " WHERE " + where
	}
	query += " ORDER BY CASE WHEN s.enabled=1 THEN 0 ELSE 1 END, s.next_run_at, s.name"
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Schedule{}
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (s *Scheduler) tick(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	nowStr := shared.FormatTime(now)
	rows, err := s.DB.DB.QueryContext(ctx, scheduleSelect+` WHERE
		(s.enabled=1 AND s.next_run_at<>'' AND s.next_run_at<=?) OR (s.retry_pending_at<>'' AND s.retry_pending_at<=?)`, nowStr, nowStr)
	if err != nil {
		s.Log.Error("scheduler query failed", "error", err)
		return
	}
	var due []Schedule
	for rows.Next() {
		sch, err := scanSchedule(rows)
		if err != nil {
			rows.Close()
			s.Log.Error("scheduler scan failed", "error", err)
			return
		}
		due = append(due, sch)
	}
	rows.Close()
	for _, sch := range due {
		s.processOne(ctx, sch, now)
	}
}

func (s *Scheduler) processOne(ctx context.Context, sch Schedule, now time.Time) {
	grace := time.Duration(s.Cfg.Execution.ScheduleMissedGraceMin) * time.Minute
	isRetry := sch.RetryPendingAt != "" && sch.RetryPendingAt <= shared.FormatTime(now)
	var anchor time.Time
	if isRetry {
		anchor, _ = shared.ParseTime(sch.RetryPendingAt)
	} else {
		anchor, _ = shared.ParseTime(sch.NextRunAt)
	}
	if anchor.IsZero() {
		return
	}
	if now.Sub(anchor) > grace {
		// The application was down for too long. Run at most one catch-up is
		// intentionally not implemented: mark missed and advance.
		if isRetry {
			_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET retry_pending_at='', last_status='missed', failure_count=failure_count+1, updated_at=? WHERE id=?`, shared.Now(), sch.ID)
		} else {
			s.markMissed(ctx, sch, now)
		}
		if s.Notify != nil {
			s.Notify(ctx, "schedule.missed", "Scheduled execution missed",
				fmt.Sprintf("Schedule %q was missed during application downtime and was not run automatically.", sch.Name),
				"/schedules/"+sch.ID)
		}
		s.Log.Warn("missed scheduled run", "schedule", sch.ID, "next_run_at", sch.NextRunAt)
		return
	}
	// Claim and advance before enqueueing so a crash cannot cause a burst.
	if isRetry {
		res, err := s.DB.DB.ExecContext(ctx, `UPDATE schedules SET retry_pending_at='', last_run_at=?, last_status='starting', updated_at=? WHERE id=? AND retry_pending_at=?`,
			shared.FormatTime(now), shared.Now(), sch.ID, sch.RetryPendingAt)
		if err != nil {
			s.Log.Error("claim retry failed", "schedule", sch.ID, "error", err)
			return
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return
		}
	} else {
		var err error
		sch, err = s.advanceAfterRun(ctx, sch, now, "starting")
		if err != nil {
			s.Log.Error("advance schedule failed", "schedule", sch.ID, "error", err)
			return
		}
	}
	if s.Enqueue == nil {
		return
	}
	// Reload retry pending cleared values.
	jobID, err := s.Enqueue(ctx, sch)
	if err != nil {
		s.Log.Error("scheduled enqueue failed", "schedule", sch.ID, "error", err)
		_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET last_status='failed', failure_count=failure_count+1, updated_at=? WHERE id=?`, shared.Now(), sch.ID)
		if s.Notify != nil {
			s.Notify(ctx, "schedule.failed", "Scheduled job could not be started",
				fmt.Sprintf("Schedule %q failed to start: %s", sch.Name, err.Error()), "/schedules/"+sch.ID)
		}
		return
	}
	s.Log.Info("scheduled job enqueued", "schedule", sch.ID, "job", jobID)
}

// markMissed advances an overdue schedule without claiming that it ran.
func (s *Scheduler) markMissed(ctx context.Context, sch Schedule, from time.Time) {
	next := ""
	enabled := 1
	if sch.ScheduleType == "once" {
		enabled = 0
	} else if sch.Cron != "" {
		loc, err := time.LoadLocation(sch.Timezone)
		if err != nil {
			loc = time.UTC
		}
		if n, err := cron.NextCron(sch.Cron, from, loc); err == nil {
			next = shared.FormatTime(n)
		} else {
			enabled = 0
		}
	} else {
		enabled = 0
	}
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET next_run_at=?, enabled=?, last_status='missed', retry_pending_at='', updated_at=?
		WHERE id=? AND next_run_at=?`, next, enabled, shared.Now(), sch.ID, sch.NextRunAt)
}

func (s *Scheduler) advanceAfterRun(ctx context.Context, sch Schedule, from time.Time, status string) (Schedule, error) {
	next := ""
	enabled := 1
	if sch.ScheduleType == "once" {
		enabled = 0
	} else {
		if sch.Cron == "" {
			enabled = 0
		} else {
			loc, err := time.LoadLocation(sch.Timezone)
			if err != nil {
				loc = time.UTC
			}
			n, err := cron.NextCron(sch.Cron, from, loc)
			if err != nil {
				enabled = 0
				s.Log.Error("invalid cron while advancing schedule", "schedule", sch.ID, "error", err)
			} else {
				next = shared.FormatTime(n)
			}
		}
	}
	now := shared.Now()
	res, err := s.DB.DB.ExecContext(ctx, `UPDATE schedules SET next_run_at=?, enabled=?, last_run_at=?, last_status=?, retry_pending_at='', updated_at=?
		WHERE id=? AND next_run_at=?`, next, enabled, shared.FormatTime(from), status, now, sch.ID, sch.NextRunAt)
	if err != nil {
		return sch, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sch, errors.New("schedule was modified concurrently")
	}
	sch.NextRunAt = next
	sch.Enabled = enabled == 1
	sch.LastRunAt = shared.FormatTime(from)
	sch.LastStatus = status
	sch.RetryPendingAt = ""
	return sch, nil
}

// OnJobFinished updates schedule state and optionally schedules a retry.
func (s *Scheduler) OnJobFinished(ctx context.Context, job executor.Job) {
	if job.ScheduleID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sch, err := Load(ctx, s.DB, job.ScheduleID)
	if err != nil {
		return
	}
	status := job.Status
	if status == "successful" {
		_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET last_status='successful', retry_count=0, retry_pending_at='', updated_at=? WHERE id=?`, shared.Now(), sch.ID)
		return
	}
	if status != "failed" && status != "timeout" {
		_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET last_status=?, updated_at=? WHERE id=?`, status, shared.Now(), sch.ID)
		return
	}
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET last_status=?, failure_count=failure_count+1, updated_at=? WHERE id=?`, status, shared.Now(), sch.ID)
	if !sch.RetryEnabled || sch.RetryCount >= sch.RetryMax || sch.RetryWaitSeconds <= 0 {
		return
	}
	nextRetry := shared.FormatTime(time.Now().Add(time.Duration(sch.RetryWaitSeconds) * time.Second))
	_, _ = s.DB.DB.ExecContext(ctx, `UPDATE schedules SET retry_pending_at=?, retry_count=retry_count+1, updated_at=? WHERE id=?`, nextRetry, shared.Now(), sch.ID)
	s.Log.Info("scheduled retry planned", "schedule", sch.ID, "at", nextRetry, "attempt", sch.RetryCount+1)
}

// ComputeNext validates and calculates the next run time for a schedule.
func ComputeNext(scheduleType, cronExpr, timezone, runAt string, from time.Time) (time.Time, error) {
	if timezone == "" {
		timezone = "UTC"
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid timezone: %w", err)
	}
	if scheduleType == "once" {
		t, err := shared.ParseTime(runAt)
		if err != nil {
			return time.Time{}, fmt.Errorf("invalid run_at: %w", err)
		}
		if t.IsZero() {
			return time.Time{}, errors.New("run_at is required for a one-time schedule")
		}
		if !t.After(from) {
			return time.Time{}, errors.New("run_at must be in the future")
		}
		return t, nil
	}
	if scheduleType != "cron" && scheduleType != "" {
		return time.Time{}, errors.New("schedule_type must be once or cron")
	}
	if strings.TrimSpace(cronExpr) == "" {
		return time.Time{}, errors.New("cron expression is required")
	}
	return cron.NextCron(cronExpr, from, loc)
}
