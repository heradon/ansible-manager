// Package notify delivers deliberately simple WebUI, SMTP and generic webhook
// notifications. Notification failures never affect job status.
package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ansible-manager/internal/executor"
	"ansible-manager/internal/secret"
	"ansible-manager/internal/shared"
	"ansible-manager/internal/store"
)

type SMTPConfig struct {
	Enabled     bool     `json:"enabled"`
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Username    string   `json:"username"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	TLS         bool     `json:"tls"`
	Password    string   `json:"password,omitempty"`
	PasswordEnc string   `json:"password_enc,omitempty"`
}

type WebhookConfig struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Secret    string `json:"secret,omitempty"`
	SecretEnc string `json:"secret_enc,omitempty"`
}

type Config struct {
	SMTP    SMTPConfig      `json:"smtp"`
	Webhook WebhookConfig   `json:"webhook"`
	Events  map[string]bool `json:"events"`
}

type Notifier struct {
	DB    *store.Store
	Vault *secret.Vault
	Log   *slog.Logger
	HTTP  *http.Client
}

func New(db *store.Store, vault *secret.Vault, log *slog.Logger) *Notifier {
	return &Notifier{DB: db, Vault: vault, Log: log, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

func defaultEvents() map[string]bool {
	return map[string]bool{
		"job_success": true, "job_failed": true, "job_canceled": true,
		"job_timeout": true, "hosts_unreachable": true, "schedule_missed": true,
		"updates_available": true,
	}
}

// Load decrypts secrets. The returned config is only for internal use.
func (n *Notifier) Load(ctx context.Context) (Config, error) {
	raw, err := n.DB.GetSetting(ctx, "notification_config", "")
	var cfg Config
	if err != nil {
		return cfg, err
	}
	if strings.TrimSpace(raw) == "" {
		cfg.Events = defaultEvents()
		cfg.SMTP.Port = 587
		cfg.SMTP.TLS = true
		return cfg, nil
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return cfg, fmt.Errorf("invalid notification settings: %w", err)
	}
	if cfg.Events == nil {
		cfg.Events = defaultEvents()
	}
	if enc := cfg.SMTP.PasswordEnc; enc != "" {
		if v, err := n.Vault.Decrypt(enc); err == nil {
			cfg.SMTP.Password = string(v)
		}
	}
	if enc := cfg.Webhook.SecretEnc; enc != "" {
		if v, err := n.Vault.Decrypt(enc); err == nil {
			cfg.Webhook.Secret = string(v)
		}
	}
	return cfg, nil
}

func Validate(cfg Config) error {
	if cfg.SMTP.Enabled {
		if strings.TrimSpace(cfg.SMTP.Host) == "" {
			return errors.New("SMTP host is required")
		}
		if cfg.SMTP.Port < 1 || cfg.SMTP.Port > 65535 {
			return errors.New("SMTP port must be valid")
		}
		if strings.TrimSpace(cfg.SMTP.From) == "" {
			return errors.New("SMTP From address is required")
		}
		if len(cfg.SMTP.To) == 0 {
			return errors.New("at least one SMTP recipient is required")
		}
		for _, to := range cfg.SMTP.To {
			if !strings.Contains(to, "@") || strings.ContainsAny(to, "\r\n") {
				return fmt.Errorf("invalid recipient address %q", to)
			}
		}
		if strings.ContainsAny(cfg.SMTP.From, "\r\n") {
			return errors.New("invalid From address")
		}
	}
	if cfg.Webhook.Enabled {
		u, err := url.Parse(cfg.Webhook.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("webhook URL must be a valid http(s) URL")
		}
	}
	return nil
}

func (n *Notifier) JobFinished(ctx context.Context, job executor.Job) {
	cfg, err := n.Load(ctx)
	if err != nil {
		n.Log.Error("cannot load notification config", "error", err)
		return
	}
	event := "job_" + job.Status
	if job.Status == "successful" {
		event = "job_success"
	} else if job.Status == "failed" {
		event = "job_failed"
	} else if job.Status == "canceled" {
		event = "job_canceled"
	} else if job.Status == "timeout" {
		event = "job_timeout"
	}
	title := fmt.Sprintf("Job %s: %s", job.Name, job.Status)
	body := fmt.Sprintf("Playbook %s finished with status %s.", job.PlaybookEntrypoint, job.Status)
	if job.Error != "" {
		body += " " + shared.Truncate(job.Error, 500)
	}
	link := "/jobs/" + job.ID
	n.webNotifications(ctx, cfg, jobRecipients(ctx, n.DB, job), event, title, body, link, job)
	if cfg.Events[event] {
		n.deliver(ctx, cfg, event, title, body, link, job)
	}
	// Detect unreachable hosts even when the job ultimately failed.
	var recap map[string]map[string]float64
	_ = json.Unmarshal([]byte(job.RecapJSON), &recap)
	unreachable := false
	for _, edge := range []string{"unreachable", "dark"} {
		for _, nhost := range recap[edge] {
			if nhost > 0 {
				unreachable = true
			}
		}
	}
	if unreachable && cfg.Events["hosts_unreachable"] {
		title := fmt.Sprintf("Hosts unreachable in job %s", job.Name)
		body := "One or more target hosts could not be reached. Review the live output for details."
		n.deliver(ctx, cfg, "hosts_unreachable", title, body, link, job)
	}
}

func jobRecipients(ctx context.Context, db *store.Store, job executor.Job) []string {
	query := `SELECT DISTINCT u.id FROM users u WHERE u.active=1 AND (u.role='admin' OR u.id=?`
	args := []any{job.CreatedBy}
	if job.TemplateID != "" {
		query += ` OR EXISTS (SELECT 1 FROM template_permissions tp WHERE tp.template_id=? AND tp.user_id=u.id AND tp.can_view=1)`
		args = append(args, job.TemplateID)
	}
	query += `)`
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids
}

func (n *Notifier) System(ctx context.Context, event, title, body, link string) {
	cfg, err := n.Load(ctx)
	if err != nil {
		return
	}
	rows, err := n.DB.DB.QueryContext(ctx, `SELECT id FROM users WHERE role='admin' AND active=1`)
	var ids []string
	if err == nil {
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
	}
	n.webNotifications(ctx, cfg, ids, event, title, body, link, executor.Job{})
	if cfg.Events[event] {
		n.deliver(ctx, cfg, event, title, body, link, executor.Job{})
	}
}

func (n *Notifier) webNotifications(ctx context.Context, cfg Config, users []string, event, title, body, link string, job executor.Job) {
	level := "info"
	switch {
	case strings.Contains(event, "failed"), strings.Contains(event, "missed"), strings.Contains(event, "unreachable"), strings.Contains(event, "timeout"):
		level = "error"
	case strings.Contains(event, "canceled"):
		level = "warning"
	}
	for _, userID := range users {
		if userID == "" {
			continue
		}
		_, err := n.DB.DB.ExecContext(ctx, `INSERT INTO notifications(id,user_id,level,title,body,link,read,created_at)
			VALUES(?,?,?,?,?,?,0,?)`, shared.NewID(), userID, level, title, body, link, shared.Now())
		if err != nil {
			n.Log.Warn("insert web notification failed", "error", err)
		}
	}
}

type webhookPayload struct {
	Event     string         `json:"event"`
	Timestamp string         `json:"timestamp"`
	Title     string         `json:"title"`
	Message   string         `json:"message"`
	Link      string         `json:"link"`
	Job       map[string]any `json:"job,omitempty"`
}

func (n *Notifier) deliver(ctx context.Context, cfg Config, event, title, body, link string, job executor.Job) {
	if cfg.SMTP.Enabled {
		if err := n.sendMail(cfg.SMTP, title, body); err != nil {
			n.Log.Error("SMTP notification failed", "event", event, "error", err)
		}
	}
	if cfg.Webhook.Enabled {
		payload := webhookPayload{Event: event, Timestamp: shared.Now(), Title: title, Message: body, Link: link}
		if job.ID != "" {
			payload.Job = map[string]any{
				"id": job.ID, "name": job.Name, "status": job.Status, "kind": job.Kind,
				"template_id": job.TemplateID, "project_id": job.ProjectID, "inventory_id": job.InventoryID,
				"environment_id": job.EnvironmentID, "playbook": job.PlaybookEntrypoint,
				"created_by": job.CreatedBy, "error": job.Error, "exit_code": job.ExitCode,
				"started_at": job.StartedAt, "finished_at": job.FinishedAt,
			}
		}
		if err := n.sendWebhook(ctx, cfg.Webhook, payload); err != nil {
			n.Log.Error("webhook notification failed", "event", event, "error", err)
		}
	}
}

func (n *Notifier) sendWebhook(ctx context.Context, cfg WebhookConfig, payload webhookPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "ansible-manager")
	if cfg.Secret != "" {
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		mac.Write(body)
		req.Header.Set("X-AM-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := n.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (n *Notifier) sendMail(cfg SMTPConfig, subject, body string) error {
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	headers := map[string]string{
		"From": cfg.From, "To": strings.Join(cfg.To, ", "),
		"Subject": subject, "Date": time.Now().Format(time.RFC1123Z),
		"MIME-Version": "1.0", "Content-Type": "text/plain; charset=UTF-8",
	}
	var msg strings.Builder
	for _, k := range []string{"From", "To", "Subject", "Date", "MIME-Version", "Content-Type"} {
		msg.WriteString(k + ": " + headers[k] + "\r\n")
	}
	msg.WriteString("\r\n" + body + "\r\n")
	var conn net.Conn
	var err error
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	if cfg.TLS && cfg.Port == 465 {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if cfg.TLS && cfg.Port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return err
			}
		}
	}
	if cfg.Username != "" && cfg.Password != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
				return err
			}
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return err
	}
	for _, to := range cfg.To {
		if err := client.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg.String())); err != nil {
		w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// SaveConfig sanitizes and encrypts secrets before storing.
func (n *Notifier) SaveConfig(ctx context.Context, cfg Config) error {
	if err := Validate(cfg); err != nil {
		return err
	}
	if cfg.SMTP.Password != "" {
		enc, err := n.Vault.Encrypt([]byte(cfg.SMTP.Password))
		if err != nil {
			return err
		}
		cfg.SMTP.PasswordEnc = enc
	}
	if cfg.Webhook.Secret != "" {
		enc, err := n.Vault.Encrypt([]byte(cfg.Webhook.Secret))
		if err != nil {
			return err
		}
		cfg.Webhook.SecretEnc = enc
	}
	cfg.SMTP.Password = ""
	cfg.Webhook.Secret = ""
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	return n.DB.SetSetting(ctx, "notification_config", string(raw))
}

// Sanitized converts a config to an API-safe representation.
func Sanitized(cfg Config) map[string]any {
	return map[string]any{
		"smtp": map[string]any{
			"enabled": cfg.SMTP.Enabled, "host": cfg.SMTP.Host, "port": cfg.SMTP.Port,
			"username": cfg.SMTP.Username, "from": cfg.SMTP.From, "to": cfg.SMTP.To,
			"tls": cfg.SMTP.TLS, "password_configured": cfg.SMTP.PasswordEnc != "",
		},
		"webhook": map[string]any{
			"enabled": cfg.Webhook.Enabled, "url": cfg.Webhook.URL,
			"secret_configured": cfg.Webhook.SecretEnc != "",
		},
		"events": cfg.Events,
	}
}

var _ = sql.ErrNoRows
