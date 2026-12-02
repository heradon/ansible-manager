import { useCallback, useEffect, useState } from "react";
import {
  Activity,
  Bell,
  Check,
  ClipboardCopy,
  Database,
  Download,
  KeyRound,
  Network,
  Plus,
  Save,
  Server,
  Settings2,
  Shield,
  Trash2,
  UploadCloud
} from "lucide-react";
import { api, downloadFile, errorMessage, qs } from "../api";
import type { Backup, Inventory, Page, SettingsData } from "../types";
import {
  Button,
  Card,
  ConfirmDialog,
  EmptyState,
  ErrorBanner,
  Field,
  formatBytes,
  formatDate,
  Loading,
  Modal,
  PageHeader,
  Pagination,
  StatusBadge,
  Toggle,
  useToast
} from "../components/ui";
import { TaskProgress } from "../components/TaskProgress";
import type { Task } from "../types";

type Tab = "general" | "notifications" | "integration" | "backups" | "tokens" | "audit";

interface AssetKitConfig {
  enabled: boolean;
  url: string;
  api_key_configured: boolean;
  inventory_ids: string[];
  ssh_user: string;
  ssh_port: number;
  last_sync_at: string;
  last_success_at: string;
  last_status: string;
  last_message: string;
  last_stats?: Record<string, unknown>;
  last_facts_at: string;
  last_facts_message: string;
}

interface NotificationForm {
  smtp: { enabled: boolean; host: string; port: number; username: string; from: string; to: string; tls: boolean; password: string; password_configured?: boolean };
  webhook: { enabled: boolean; url: string; secret: string; secret_configured?: boolean };
  events: Record<string, boolean>;
}

export function SettingsPage() {
  const toast = useToast();
  const [tab, setTab] = useState<Tab>("general");
  const [settings, setSettings] = useState<SettingsData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    try {
      setSettings(await api<SettingsData>("/api/v1/settings"));
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  if (loading) return <Loading />;
  if (error || !settings) return <ErrorBanner message={error || "Settings unavailable"} onRetry={() => void load()} />;

  return (
    <div className="page">
      <PageHeader title="Settings" subtitle="Runtime safety, AssetKit synchronization, notifications, encrypted backups, API tokens and audit history." />
      <div className="tabs">
        <button className={tab === "general" ? "active" : ""} onClick={() => setTab("general")}><Settings2 size={15} /> General</button>
        <button className={tab === "notifications" ? "active" : ""} onClick={() => setTab("notifications")}><Bell size={15} /> Notifications</button>
        <button className={tab === "integration" ? "active" : ""} onClick={() => setTab("integration")}><Network size={15} /> Asset management</button>
        <button className={tab === "backups" ? "active" : ""} onClick={() => setTab("backups")}><Database size={15} /> Backups</button>
        <button className={tab === "tokens" ? "active" : ""} onClick={() => setTab("tokens")}><KeyRound size={15} /> API tokens</button>
        <button className={tab === "audit" ? "active" : ""} onClick={() => setTab("audit")}><Activity size={15} /> Audit log</button>
      </div>
      {tab === "general" && <GeneralSettings settings={settings} onSaved={() => void load()} />}
      {tab === "notifications" && <NotificationSettings settings={settings} onSaved={() => void load()} />}
      {tab === "integration" && <AssetKitSettings />}
      {tab === "backups" && <BackupSettings settings={settings} onSaved={() => void load()} />}
      {tab === "tokens" && <TokenSettings />}
      {tab === "audit" && <AuditSettings />}
    </div>
  );
}

function GeneralSettings({ settings, onSaved }: { settings: SettingsData; onSaved: () => void }) {
  const toast = useToast();
  const [hostKey, setHostKey] = useState(settings.host_key_checking);
  const [servers, setServers] = useState(settings.galaxy_servers.length ? settings.galaxy_servers : [{ name: "galaxy", url: "https://galaxy.ansible.com" }]);
  const [executionRetention, setExecutionRetention] = useState(settings.execution_retention_days || String(settings.config.retention_execution_days || 30));
  const [auditRetention, setAuditRetention] = useState(settings.audit_retention_days || String(settings.config.retention_audit_days || 180));
  const [updateChecks, setUpdateChecks] = useState(settings.update_check_enabled);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const save = async () => {
    setBusy(true);
    try {
      await api("/api/v1/settings", {
        method: "PUT",
        body: {
          host_key_checking: hostKey,
          galaxy_servers: servers.filter((server) => server.name && server.url),
          execution_retention_days: Number(executionRetention),
          audit_retention_days: Number(auditRetention),
          update_check_enabled: updateChecks
        }
      });
      toast.push("success", "General settings saved.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="settings-layout">
      <div className="settings-main">
        <Card>
          <div className="card-heading"><div><h2>Execution safety</h2><p>Applied to all Ansible runs and maintenance jobs.</p></div></div>
          <Toggle checked={hostKey} onChange={setHostKey} label="Verify SSH host keys" description="Recommended. Disabling weakens SSH security and should only be used in controlled lab environments." />
          <div className="form-grid two">
            <Field label="Execution retention (days)" hint="Completed jobs, events and raw logs older than this are removed."><input className="input" type="number" min={1} max={3650} value={executionRetention} onChange={(e) => setExecutionRetention(e.target.value)} /></Field>
            <Field label="Audit retention (days)"><input className="input" type="number" min={1} max={3650} value={auditRetention} onChange={(e) => setAuditRetention(e.target.value)} /></Field>
          </div>
          <Toggle checked={updateChecks} onChange={setUpdateChecks} label="Check for runtime updates daily" description="Updates are detected and notified only. They are never installed automatically." />
        </Card>
        <Card>
          <div className="card-heading"><div><h2>Galaxy servers</h2><p>The first server is used for management and searches; all are available to ansible-galaxy.</p></div><Button size="sm" variant="secondary" icon={<Plus size={14} />} onClick={() => setServers((current) => [...current, { name: "", url: "" }])}>Add server</Button></div>
          {servers.map((server, index) => (
            <div className="server-row" key={index}>
              <Field label="Name"><input className="input" value={server.name} onChange={(e) => setServers((current) => current.map((item, i) => i === index ? { ...item, name: e.target.value } : item))} /></Field>
              <Field label="URL"><input className="input" value={server.url} onChange={(e) => setServers((current) => current.map((item, i) => i === index ? { ...item, url: e.target.value } : item))} /></Field>
              <button className="icon-btn" onClick={() => setServers((current) => current.filter((_, i) => i !== index))}><Trash2 size={15} /></button>
            </div>
          ))}
          {error && <div className="form-error">{error}</div>}
          <Button variant="primary" icon={<Save size={15} />} loading={busy} onClick={() => void save()}>Save general settings</Button>
        </Card>
      </div>
      <aside className="settings-side">
        <Card>
          <h2>System</h2>
          <dl className="detail-list">
            <div><dt>Version</dt><dd>{settings.version}</dd></div>
            <div><dt>Listen</dt><dd><code>{String(settings.config.listen)}</code></dd></div>
            <div><dt>Data directory</dt><dd className="break"><code>{String(settings.config.data_dir)}</code></dd></div>
            <div><dt>Timezone</dt><dd>{String(settings.config.timezone)}</dd></div>
            <div><dt>Max parallel jobs</dt><dd>{String(settings.config.max_parallel)}</dd></div>
            <div><dt>Per inventory</dt><dd>{String(settings.config.per_inventory_parallel)}</dd></div>
            <div><dt>Host locks</dt><dd>{settings.config.host_locks ? "Enabled" : "Disabled"}</dd></div>
            <div><dt>Session TTL</dt><dd>{String(settings.config.session_ttl_hours)} h</dd></div>
          </dl>
          <div className="info-box small">Core server, path and parallelism settings live in <code>config.yaml</code> and are applied at startup.</div>
          <Button size="sm" variant="secondary" onClick={() => window.open("/swagger/", "_blank", "noopener")}>OpenAPI / Swagger</Button>
        </Card>
      </aside>
    </div>
  );
}

function NotificationSettings({ settings, onSaved }: { settings: SettingsData; onSaved: () => void }) {
  const toast = useToast();
  const raw = settings.notifications as Record<string, any>;
  const [form, setForm] = useState<NotificationForm>({
    smtp: {
      enabled: Boolean(raw?.smtp?.enabled), host: String(raw?.smtp?.host || ""), port: Number(raw?.smtp?.port || 587),
      username: String(raw?.smtp?.username || ""), from: String(raw?.smtp?.from || ""),
      to: Array.isArray(raw?.smtp?.to) ? raw.smtp.to.join(", ") : "", tls: raw?.smtp?.tls !== false,
      password: "", password_configured: Boolean(raw?.smtp?.password_configured)
    },
    webhook: {
      enabled: Boolean(raw?.webhook?.enabled), url: String(raw?.webhook?.url || ""), secret: "",
      secret_configured: Boolean(raw?.webhook?.secret_configured)
    },
    events: {
      job_success: raw?.events?.job_success !== false, job_failed: raw?.events?.job_failed !== false,
      job_canceled: raw?.events?.job_canceled !== false, job_timeout: raw?.events?.job_timeout !== false,
      hosts_unreachable: raw?.events?.hosts_unreachable !== false, schedule_missed: raw?.events?.schedule_missed !== false,
      updates_available: raw?.events?.updates_available !== false
    }
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const save = async () => {
    setBusy(true);
    try {
      await api("/api/v1/settings", {
        method: "PUT",
        body: {
          notifications: {
            smtp: { ...form.smtp, to: form.smtp.to.split(",").map((item) => item.trim()).filter(Boolean) },
            webhook: form.webhook,
            events: form.events
          }
        }
      });
      toast.push("success", "Notification settings saved.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="settings-layout">
      <div className="settings-main">
        <Card>
          <div className="card-heading"><div><h2>Email (SMTP)</h2><p>Simple delivery only; failures never change job status.</p></div></div>
          <Toggle checked={form.smtp.enabled} onChange={(v) => setForm({ ...form, smtp: { ...form.smtp, enabled: v } })} label="Enable email notifications" />
          {form.smtp.enabled && (
            <div className="form-grid">
              <div className="form-grid two">
                <Field label="SMTP host" required><input className="input" value={form.smtp.host} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, host: e.target.value } })} /></Field>
                <Field label="Port" required><input className="input" type="number" value={form.smtp.port} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, port: Number(e.target.value) } })} /></Field>
              </div>
              <div className="form-grid two">
                <Field label="Username"><input className="input" value={form.smtp.username} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, username: e.target.value } })} /></Field>
                <Field label="Password" hint={form.smtp.password_configured ? "A password is configured. Leave blank to keep it." : ""}><input className="input" type="password" value={form.smtp.password} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, password: e.target.value } })} autoComplete="new-password" /></Field>
              </div>
              <div className="form-grid two">
                <Field label="From address" required><input className="input" value={form.smtp.from} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, from: e.target.value } })} /></Field>
                <Field label="Recipients" required hint="Comma separated addresses."><input className="input" value={form.smtp.to} onChange={(e) => setForm({ ...form, smtp: { ...form.smtp, to: e.target.value } })} /></Field>
              </div>
              <Toggle checked={form.smtp.tls} onChange={(v) => setForm({ ...form, smtp: { ...form.smtp, tls: v } })} label="Use TLS / STARTTLS" />
            </div>
          )}
        </Card>
        <Card>
          <div className="card-heading"><div><h2>Webhook</h2><p>Fixed JSON payload, optionally signed with HMAC-SHA256.</p></div></div>
          <Toggle checked={form.webhook.enabled} onChange={(v) => setForm({ ...form, webhook: { ...form.webhook, enabled: v } })} label="Enable outgoing webhook" />
          {form.webhook.enabled && (
            <div className="form-grid">
              <Field label="Webhook URL" required><input className="input" value={form.webhook.url} onChange={(e) => setForm({ ...form, webhook: { ...form.webhook, url: e.target.value } })} placeholder="https://example.com/hooks/ansible" /></Field>
              <Field label="HMAC secret" hint={form.webhook.secret_configured ? "A secret is configured. Leave blank to keep it." : "Header X-AM-Signature: sha256=…"}><input className="input" type="password" value={form.webhook.secret} onChange={(e) => setForm({ ...form, webhook: { ...form.webhook, secret: e.target.value } })} autoComplete="new-password" /></Field>
            </div>
          )}
        </Card>
        <Card>
          <div className="card-heading"><div><h2>Events</h2><p>WebUI, email and webhook delivery share these switches.</p></div></div>
          <div className="event-toggle-grid">
            {[
              ["job_success", "Job successful"], ["job_failed", "Job failed"], ["job_canceled", "Job canceled"],
              ["job_timeout", "Job timeout"], ["hosts_unreachable", "Hosts unreachable"],
              ["schedule_missed", "Scheduled run missed"], ["updates_available", "Runtime updates available"]
            ].map(([key, label]) => (
              <Toggle key={key} checked={form.events[key]} onChange={(v) => setForm({ ...form, events: { ...form.events, [key]: v } })} label={label} />
            ))}
          </div>
          {error && <div className="form-error">{error}</div>}
          <Button variant="primary" icon={<Save size={15} />} loading={busy} onClick={() => void save()}>Save notifications</Button>
        </Card>
      </div>
      <aside className="settings-side">
        <Card>
          <h2>Webhook payload</h2>
          <p className="muted">Every delivery contains these fields. There are no custom payload templates.</p>
          <pre className="variables-preview">{`{
  "event": "job_failed",
  "timestamp": "2026-01-01T12:00:00Z",
  "title": "Job update failed",
  "message": "…",
  "link": "/jobs/<id>",
  "job": {
    "id": "…",
    "name": "…",
    "status": "failed",
    "playbook": "site.yml"
  }
}`}</pre>
        </Card>
      </aside>
    </div>
  );
}

function AssetKitSettings() {
  const toast = useToast();
  const [config, setConfig] = useState<AssetKitConfig | null>(null);
  const [inventories, setInventories] = useState<Inventory[]>([]);
  const [apiKey, setApiKey] = useState("");
  const [busy, setBusy] = useState<"" | "save" | "test" | "sync">("");
  const [message, setMessage] = useState("");
  const [error, setError] = useState("");

  const loadConfig = useCallback(async () => {
    try {
      const [response, inventoryResponse] = await Promise.all([
        api<AssetKitConfig>("/api/v1/integrations/assetkit"),
        api<Page<Inventory>>("/api/v1/inventories?page_size=200")
      ]);
      setConfig(response);
      setInventories(inventoryResponse.items || []);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  }, []);

  useEffect(() => { void loadConfig(); }, [loadConfig]);

  if (!config) return error ? <ErrorBanner message={error} onRetry={() => void loadConfig()} /> : <Loading />;

  const update = (patch: Partial<AssetKitConfig>) => setConfig((current) => current ? { ...current, ...patch } : current);
  const toggleInventory = (id: string) => {
    update({ inventory_ids: config.inventory_ids.includes(id) ? config.inventory_ids.filter((item) => item !== id) : [...config.inventory_ids, id] });
  };

  const save = async () => {
    setBusy("save"); setError("");
    try {
      const response = await api<AssetKitConfig>("/api/v1/integrations/assetkit", {
        method: "PUT",
        body: {
          enabled: config.enabled,
          url: config.url,
          api_key: apiKey,
          inventory_ids: config.inventory_ids,
          ssh_user: config.ssh_user,
          ssh_port: Number(config.ssh_port)
        }
      });
      setConfig(response);
      setApiKey("");
      setMessage("Settings saved.");
      toast.push("success", "AssetKit settings saved.");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy("");
    }
  };

  const test = async () => {
    setBusy("test"); setError(""); setMessage("");
    try {
      const response = await api<{ ok: boolean; info: Record<string, unknown> }>("/api/v1/integrations/assetkit/test", { method: "POST" });
      const user = response.info?.user as Record<string, unknown> | undefined;
      setMessage(`Connection OK${user?.username ? ` as ${String(user.username)}` : ""}.`);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy("");
    }
  };

  const sync = async () => {
    setBusy("sync"); setError(""); setMessage("");
    try {
      const response = await api<{ stats: Record<string, number> }>("/api/v1/integrations/assetkit/sync", { method: "POST" });
      const s = response.stats || {};
      setMessage(`Sync complete: ${s.assets ?? 0} assets, ${s.added ?? 0} added, ${s.updated ?? 0} updated, ${s.removed ?? 0} removed.`);
      await loadConfig();
      toast.push("success", "AssetKit synchronization completed.");
    } catch (e) {
      setError(errorMessage(e));
      await loadConfig();
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="settings-layout">
      <div className="settings-main">
        <Card>
          <div className="card-heading"><div><h2>AssetKit connection</h2><p>AssetKit is the source of truth for assets. Only assets with the boolean field <code>ansible_enabled</code> are imported.</p></div><StatusBadge status={config.enabled ? "successful" : "canceled"} label={config.enabled ? "Enabled" : "Disabled"} /></div>
          {error && <div className="form-error">{error}</div>}
          {message && <div className="info-box small">{message}</div>}
          <Toggle checked={config.enabled} onChange={(value) => update({ enabled: value })} label="Enable AssetKit synchronization" description="Runs every five minutes and can be triggered manually." />
          <div className="form-grid two">
            <Field label="AssetKit URL" required><input className="input" value={config.url} onChange={(e) => update({ url: e.target.value })} placeholder="http://127.0.0.1:8081" /></Field>
            <Field label="API key" hint={config.api_key_configured ? "A key is stored. Leave blank to keep it." : "Create a write-scoped token in AssetKit."}><input className="input" type="password" value={apiKey} onChange={(e) => setApiKey(e.target.value)} placeholder={config.api_key_configured ? "••••••••" : "ak_…"} autoComplete="new-password" /></Field>
            <Field label="SSH user for new hosts"><input className="input" value={config.ssh_user} onChange={(e) => update({ ssh_user: e.target.value })} placeholder="root" /></Field>
            <Field label="SSH port for new hosts"><input className="input" type="number" min={1} max={65535} value={config.ssh_port} onChange={(e) => update({ ssh_port: Number(e.target.value) })} /></Field>
          </div>
          <div className="row-actions">
            <Button variant="primary" icon={<Save size={15} />} loading={busy === "save"} onClick={() => void save()}>Save connection</Button>
            <Button variant="secondary" loading={busy === "test"} onClick={() => void test()} disabled={!config.api_key_configured}>Test connection</Button>
            <Button variant="secondary" loading={busy === "sync"} onClick={() => void sync()} disabled={!config.enabled || config.inventory_ids.length === 0}>Sync now</Button>
          </div>
          <p className="muted small">Save settings before testing or synchronizing.</p>
        </Card>

        <Card>
          <div className="card-heading"><div><h2>Inventories to synchronize</h2><p>Enabled AssetKit assets are added to every selected inventory. Manual hosts remain untouched.</p></div><span className="muted">{config.inventory_ids.length} selected</span></div>
          {inventories.length === 0 ? <div className="info-box small">No inventories exist yet.</div> : (
            <div className="host-check-list">
              {inventories.map((inventory) => (
                <label key={inventory.id} className="checkbox-row">
                  <input type="checkbox" checked={config.inventory_ids.includes(inventory.id)} onChange={() => toggleInventory(inventory.id)} />
                  <strong>{inventory.name}</strong>
                  <span className="muted">{inventory.host_count} hosts</span>
                </label>
              ))}
            </div>
          )}
          <div className="info-box small">
            Synchronization adds <code>assetkit_managed</code>, <code>assetkit_asset_id</code>, <code>assetkit_external_id</code>, <code>assetkit_status</code> and <code>assetkit_tags</code> host variables. Hosts that were managed by an earlier synchronization and are no longer enabled are removed; manually managed hosts are never deleted.
          </div>
        </Card>
      </div>
      <aside className="settings-side">
        <Card>
          <h2>Last synchronization</h2>
          <dl className="detail-list">
            <div><dt>Status</dt><dd>{config.last_status ? <StatusBadge status={config.last_status === "success" ? "successful" : config.last_status} /> : "Not run"}</dd></div>
            <div><dt>Last attempt</dt><dd>{config.last_sync_at ? formatDate(config.last_sync_at) : "—"}</dd></div>
            <div><dt>Last success</dt><dd>{config.last_success_at ? formatDate(config.last_success_at) : "—"}</dd></div>
            <div><dt>Last facts push</dt><dd>{config.last_facts_at ? formatDate(config.last_facts_at) : "—"}</dd></div>
          </dl>
          {config.last_message && <p className="muted small" style={{ marginTop: 10 }}>{config.last_message}</p>}
          {config.last_facts_message && <p className="muted small" style={{ marginTop: 6 }}>{config.last_facts_message}</p>}
        </Card>
        <Card>
          <h2>Fact flow</h2>
          <p className="muted small">After a job, Ansible Manager extracts selected facts from Ansible Runner and pushes RAM, CPU, OS, IP, MAC, vendor, model, serial and firmware fields back to the matching AssetKit asset.</p>
          <p className="muted small" style={{ marginTop: 8 }}>The playbook must gather facts. Facts are matched through <code>assetkit_external_id</code>; jobs in non-selected inventories are ignored.</p>
        </Card>
      </aside>
    </div>
  );
}

function BackupSettings({ settings, onSaved }: { settings: SettingsData; onSaved: () => void }) {
  const toast = useToast();
  const backup = settings.backup as Record<string, any>;
  const [items, setItems] = useState<Backup[]>([]);
  const [defaultKind, setDefaultKind] = useState(String(backup.kind || "full"));
  const [passphrase, setPassphrase] = useState("");
  const [autoEnabled, setAutoEnabled] = useState(Boolean(backup.auto_enabled));
  const [autoCron, setAutoCron] = useState(String(backup.cron || "0 2 * * *"));
  const [retention, setRetention] = useState(String(backup.retention_days || settings.config.backup_retention_days || 14));
  const [kind, setKind] = useState(String(backup.kind || "full"));
  const [createOpen, setCreateOpen] = useState(false);
  const [task, setTask] = useState<Task | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [deleteItem, setDeleteItem] = useState<Backup | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await api<{ items: Backup[]; passphrase_configured: boolean }>("/api/v1/backups");
      setItems(response.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const saveConfig = async () => {
    setBusy(true);
    try {
      await api("/api/v1/settings", {
        method: "PUT",
        body: {
          backup_auto_enabled: autoEnabled,
          backup_auto_cron: autoCron,
          backup_kind: defaultKind,
          backup_retention_days: Number(retention),
          ...(passphrase ? { backup_passphrase: passphrase } : {})
        }
      });
      setPassphrase("");
      toast.push("success", "Backup settings saved.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  if (loading) return <Loading />;

  return (
    <div className="settings-layout">
      <div className="settings-main">
        <Card>
          <div className="card-heading"><div><h2>Encrypted backups</h2><p>Archives are encrypted with a passphrase using scrypt and AES-256-GCM.</p></div><Button variant="primary" icon={<UploadCloud size={15} />} onClick={() => setCreateOpen(true)}>Create backup</Button></div>
          {error && <div className="form-error">{error}</div>}
          {items.length === 0 ? <EmptyState icon={<Database size={26} />} title="No backups yet" description="Create a full or configuration-only encrypted backup." /> : (
            <div className="table-wrap">
              <table className="table">
                <thead><tr><th>Created</th><th>Name</th><th>Kind</th><th>Size</th><th>Status</th><th /></tr></thead>
                <tbody>
                  {items.map((item) => (
                    <tr key={item.id}>
                      <td>{formatDate(item.created_at)}</td>
                      <td><code>{item.name}</code></td>
                      <td><span className="category-pill">{item.kind}</span></td>
                      <td>{formatBytes(item.size_bytes)}</td>
                      <td><StatusBadge status={item.status} />{item.error && <div className="inline-error">{item.error}</div>}</td>
                      <td><div className="row-actions"><button className="icon-btn" disabled={item.status !== "completed"} onClick={() => void downloadFile(`/api/v1/backups/${item.id}/download`, item.name)}><Download size={15} /></button><button className="icon-btn" onClick={() => setDeleteItem(item)}><Trash2 size={15} /></button></div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
        <Card>
          <div className="card-heading"><div><h2>Backup schedule & retention</h2><p>Restore is intentionally CLI-only and requires a stopped application.</p></div></div>
          <div className="form-grid two">
            <Field label="Default backup kind">
              <select className="input" value={defaultKind} onChange={(e) => setDefaultKind(e.target.value)}>
                <option value="full">Full (including runtimes & history)</option>
                <option value="config">Configuration only</option>
              </select>
            </Field>
            <Field label="Retention (days)"><input className="input" type="number" min={1} max={3650} value={retention} onChange={(e) => setRetention(e.target.value)} /></Field>
            <Field label="Backup passphrase" hint={backup.passphrase_configured ? "A passphrase is stored. Leave blank to keep it." : "Required for automatic backups."}><input className="input" type="password" value={passphrase} onChange={(e) => setPassphrase(e.target.value)} autoComplete="new-password" /></Field>
            <Field label="Schedule cron"><input className="input mono" value={autoCron} onChange={(e) => setAutoCron(e.target.value)} /></Field>
          </div>
          <Toggle checked={autoEnabled} onChange={setAutoEnabled} label="Enable scheduled backups" description="One backup per cron occurrence; missed backup intervals after downtime are not replayed." />
          <Button variant="primary" icon={<Save size={15} />} loading={busy} onClick={() => void saveConfig()}>Save backup settings</Button>
        </Card>
      </div>
      <aside className="settings-side">
        <Card>
          <h2>Restore via CLI</h2>
          <p className="muted">Stop the service, then restore the encrypted archive:</p>
          <pre className="code-block">./ansible-manager --restore backup.ambackup \
  --config config.yaml</pre>
          <p className="muted small">A safety copy is kept in the data directory until a successful restore completes. Rebuild environments if absolute paths changed.</p>
        </Card>
      </aside>
      {createOpen && (
        <Modal open onClose={() => setCreateOpen(false)} title="Create encrypted backup" footer={<><Button variant="ghost" onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" onClick={async () => {
          try {
            const response = await api<{ task: Task }>("/api/v1/backups", { method: "POST", body: { kind, passphrase } });
            setCreateOpen(false);
            setTask(response.task);
            void load();
          } catch (e) {
            setError(errorMessage(e));
          }
        }}>Start backup</Button></>}>
          <div className="form-grid">
            <Field label="Kind">
              <select className="input" value={kind} onChange={(e) => setKind(e.target.value)}><option value="full">Full backup</option><option value="config">Configuration only</option></select>
            </Field>
            <Field label="Passphrase" hint="Leave blank to use the stored backup passphrase."><input className="input" type="password" value={passphrase} onChange={(e) => setPassphrase(e.target.value)} autoComplete="new-password" /></Field>
            <div className="info-box small">A config backup contains the database, master key, credentials, config, projects and Git history. Installed runtimes must be rebuilt. A full backup also contains runtimes, Galaxy content and execution logs.</div>
          </div>
        </Modal>
      )}
      {task && (
        <Modal open onClose={() => { setTask(null); void load(); }} title="Backup in progress" footer={<Button variant="ghost" onClick={() => { setTask(null); void load(); }}>Close</Button>}>
          <TaskProgress taskId={task.id} initial={task} onDone={(result) => { if (result.status === "success") toast.push("success", "Backup completed."); void load(); }} />
        </Modal>
      )}
      {deleteItem && (
        <ConfirmDialog open title="Delete backup?" message={`Delete ${deleteItem.name}? The encrypted archive will be removed from disk.`} onCancel={() => setDeleteItem(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/backups/${deleteItem.id}`, { method: "DELETE" });
            toast.push("success", "Backup deleted.");
            setDeleteItem(null);
            void load();
          } catch (e) {
            toast.push("error", errorMessage(e));
            setDeleteItem(null);
          }
        }} />
      )}
    </div>
  );
}

function TokenSettings() {
  const toast = useToast();
  const [tokens, setTokens] = useState<{ id: string; name: string; prefix: string; created_at: string; last_used_at?: string; expires_at?: string }[]>([]);
  const [loading, setLoading] = useState(true);
  const [createOpen, setCreateOpen] = useState(false);
  const [created, setCreated] = useState<string | null>(null);
  const [name, setName] = useState("");
  const [days, setDays] = useState(0);
  const [error, setError] = useState("");
  const [revoke, setRevoke] = useState<{ id: string; name: string } | null>(null);

  const load = useCallback(async () => {
    try {
      const response = await api<{ items: typeof tokens }>("/api/v1/api-tokens");
      setTokens(response.items);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  if (loading) return <Loading />;
  return (
    <div className="settings-layout">
      <div className="settings-main">
        <Card>
          <div className="card-heading"><div><h2>Personal API tokens</h2><p>Bearer tokens inherit your role and permissions. The full token is shown once.</p></div><Button variant="primary" icon={<Plus size={15} />} onClick={() => setCreateOpen(true)}>Create token</Button></div>
          {error && <div className="form-error">{error}</div>}
          {tokens.length === 0 ? <EmptyState icon={<KeyRound size={24} />} title="No API tokens" description="Create a token for CI jobs or external integrations." /> : (
            <div className="table-wrap">
              <table className="table">
                <thead><tr><th>Name</th><th>Prefix</th><th>Created</th><th>Last used</th><th>Expires</th><th /></tr></thead>
                <tbody>
                  {tokens.map((token) => (
                    <tr key={token.id}>
                      <td><strong>{token.name}</strong></td>
                      <td><code>{token.prefix}…</code></td>
                      <td>{formatDate(token.created_at)}</td>
                      <td>{token.last_used_at ? formatDate(token.last_used_at) : "Never"}</td>
                      <td>{token.expires_at ? formatDate(token.expires_at) : "No expiry"}</td>
                      <td><button className="icon-btn" onClick={() => setRevoke(token)}><Trash2 size={15} /></button></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      </div>
      <aside className="settings-side">
        <Card>
          <h2>Authentication</h2>
          <pre className="code-block">Authorization: Bearer am_…</pre>
          <p className="muted">API tokens do not require a CSRF header. Cookie sessions require <code>X-CSRF-Token</code>. Tokens can never exceed the permissions of their owner.</p>
        </Card>
      </aside>
      {createOpen && (
        <Modal open onClose={() => setCreateOpen(false)} title="Create API token" footer={<><Button variant="ghost" onClick={() => setCreateOpen(false)}>Cancel</Button><Button variant="primary" onClick={async () => {
          try {
            const response = await api<{ token: string }>("/api/v1/api-tokens", { method: "POST", body: { name, expires_days: days } });
            setCreated(response.token);
            setCreateOpen(false);
            void load();
          } catch (e) {
            setError(errorMessage(e));
          }
        }}>Create token</Button></>}>
          <div className="form-grid">
            <Field label="Token name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
            <Field label="Expires after (days)" hint="0 means no expiry."><input className="input" type="number" min={0} max={3650} value={days} onChange={(e) => setDays(Number(e.target.value))} /></Field>
          </div>
        </Modal>
      )}
      {created && (
        <Modal open onClose={() => setCreated(null)} title="Copy your API token now" footer={<Button variant="primary" onClick={() => setCreated(null)}>I saved the token</Button>}>
          <div className="token-reveal">
            <p>This token is shown only once and cannot be recovered.</p>
            <code>{created}</code>
            <Button variant="secondary" icon={<ClipboardCopy size={15} />} onClick={() => { void navigator.clipboard.writeText(created); toast.push("success", "Token copied."); }}>Copy token</Button>
          </div>
        </Modal>
      )}
      {revoke && (
        <ConfirmDialog open title="Revoke API token?" message={`External clients using “${revoke.name}” will lose access immediately.`} confirmLabel="Revoke" onCancel={() => setRevoke(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/api-tokens/${revoke.id}`, { method: "DELETE" });
            toast.push("success", "API token revoked.");
            setRevoke(null);
            void load();
          } catch (e) {
            toast.push("error", errorMessage(e));
          }
        }} />
      )}
    </div>
  );
}

function AuditSettings() {
  const [items, setItems] = useState<Record<string, unknown>[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const pageSize = 30;

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api<Page<Record<string, unknown>>>(`/api/v1/audit${qs({ page, page_size: pageSize, q: query })}`);
      setItems(response.items);
      setTotal(response.total || 0);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [page, query]);

  useEffect(() => { void load(); }, [load]);

  return (
    <Card>
      <div className="card-heading"><div><h2>Audit log</h2><p>Administrative changes, logins, job starts, cancellations and backups.</p></div></div>
      <div className="filter-bar"><input className="input" placeholder="Search audit log…" value={query} onChange={(e) => { setQuery(e.target.value); setPage(1); }} /></div>
      {error && <div className="form-error">{error}</div>}
      {loading ? <Loading /> : items.length === 0 ? <EmptyState icon={<Activity size={24} />} title="No audit entries" description="Relevant actions will be recorded here." /> : (
        <>
          <div className="table-wrap">
            <table className="table compact-table">
              <thead><tr><th>Time</th><th>User</th><th>Action</th><th>Object</th><th>Details</th></tr></thead>
              <tbody>
                {items.map((item, index) => (
                  <tr key={`${item.id}-${index}`}>
                    <td className="mono">{formatDate(String(item.timestamp))}</td>
                    <td>{String(item.username || "—")}</td>
                    <td><code>{String(item.action)}</code></td>
                    <td>{String(item.object_type || "—")} <span className="subtle">{String(item.object_id || "").slice(0, 12)}</span></td>
                    <td className="audit-details">{String(item.details || "")}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <Pagination page={page} pageSize={pageSize} total={total} onChange={setPage} />
        </>
      )}
    </Card>
  );
}
