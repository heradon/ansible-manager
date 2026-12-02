import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { CalendarClock, Clock3, Pencil, Plus, RefreshCw, Trash2 } from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage } from "../api";
import type { Environment, Inventory, JobTemplate, Page, Schedule, ScheduleOptions } from "../types";
import {
  Button,
  Card,
  ConfirmDialog,
  EmptyState,
  ErrorBanner,
  Field,
  formatDate,
  formatRelative,
  Loading,
  Modal,
  PageHeader,
  StatusBadge,
  Toggle,
  useToast
} from "../components/ui";

export function SchedulesPage() {
  const { user } = useAuth();
  const navigate = useNavigate();
  const toast = useToast();
  const [schedules, setSchedules] = useState<Schedule[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<Schedule | "new" | null>(null);
  const [deleting, setDeleting] = useState<Schedule | null>(null);
  const canManage = user?.role === "admin" || user?.role === "operator";

  const load = useCallback(async () => {
    try {
      const response = await api<{ items: Schedule[] }>("/api/v1/schedules");
      setSchedules(response.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(load, 15_000);
    return () => window.clearInterval(timer);
  }, [load]);

  const toggleEnabled = async (schedule: Schedule) => {
    try {
      await api(`/api/v1/schedules/${schedule.id}`, {
        method: "PATCH",
        body: {
          name: schedule.name,
          template_id: schedule.template_id,
          enabled: !schedule.enabled,
          schedule_type: schedule.schedule_type,
          cron: schedule.cron,
          timezone: schedule.timezone,
          run_at: schedule.run_at,
          retry_enabled: schedule.retry_enabled,
          retry_max: schedule.retry_max,
          retry_wait_seconds: schedule.retry_wait_seconds,
          params: schedule.params,
          options: schedule.options
        }
      });
      toast.push("success", schedule.enabled ? "Schedule paused." : "Schedule enabled.");
      void load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  if (loading) return <Loading />;
  if (!canManage) return <ErrorBanner message="Viewers cannot manage schedules." />;

  return (
    <div className="page">
      <PageHeader
        title="Schedules"
        subtitle="Persistent cron schedules for prepared job templates, with timezone-aware next runs."
        actions={<><Button variant="ghost" icon={<RefreshCw size={15} />} onClick={() => void load()}>Refresh</Button><Button variant="primary" icon={<Plus size={16} />} onClick={() => setEditing("new")}>New schedule</Button></>}
      />
      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      {schedules.length === 0 ? (
        <EmptyState icon={<CalendarClock size={28} />} title="No schedules" description="Schedule a shared job template to run daily, weekly, monthly or with a custom cron expression." action={<Button variant="primary" onClick={() => setEditing("new")}>Create schedule</Button>} />
      ) : (
        <Card>
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Active</th><th>Schedule</th><th>Timing</th><th>Next run</th><th>Last run</th><th>Status</th><th /></tr></thead>
              <tbody>
                {schedules.map((schedule) => (
                  <tr key={schedule.id}>
                    <td>
                      <button
                        className={`switch small ${schedule.enabled ? "on" : ""}`}
                        onClick={() => void toggleEnabled(schedule)}
                        role="switch"
                        aria-checked={schedule.enabled}
                        disabled={schedule.schedule_type === "once" && !schedule.next_run_at}
                        title="Toggle schedule"
                      >
                        <span />
                      </button>
                    </td>
                    <td><strong>{schedule.name}</strong><div className="subtle"><button className="link-button" onClick={() => navigate(`/templates/${schedule.template_id}`)}>{schedule.template_name || schedule.template_id}</button></div></td>
                    <td>{schedule.schedule_type === "once" ? <>Once at {formatDate(schedule.run_at)}</> : <><code className="inline-code">{schedule.cron}</code><div className="subtle">{schedule.timezone}</div></>}
                      {schedule.retry_enabled && <div className="subtle">retry {schedule.retry_count}/{schedule.retry_max} · {schedule.retry_wait_seconds}s</div>}
                    </td>
                    <td>{schedule.enabled ? formatRelative(schedule.next_run_at) : <span className="subtle">paused</span>}</td>
                    <td>{schedule.last_run_at ? <>{formatRelative(schedule.last_run_at)}<div className="subtle"><StatusBadge status={schedule.last_status} /></div></> : "—"}</td>
                    <td>{schedule.last_status === "missed" && <span className="missed-label"><Clock3 size={13} /> Missed while stopped</span>}</td>
                    <td><div className="row-actions"><button className="icon-btn" onClick={() => setEditing(schedule)}><Pencil size={15} /></button><button className="icon-btn" onClick={() => setDeleting(schedule)}><Trash2 size={15} /></button></div></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Card>
      )}
      {editing && <ScheduleModal schedule={editing === "new" ? undefined : editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); void load(); }} />}
      {deleting && (
        <ConfirmDialog open title={`Delete schedule “${deleting.name}”?`} message="Already queued jobs are not canceled." onCancel={() => setDeleting(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/schedules/${deleting.id}`, { method: "DELETE" });
            toast.push("success", "Schedule deleted.");
            setDeleting(null);
            void load();
          } catch (e) {
            toast.push("error", errorMessage(e));
            setDeleting(null);
          }
        }} />
      )}
    </div>
  );
}

type TimingMode = "daily" | "weekly" | "monthly" | "custom" | "once";

function ScheduleModal({ schedule, onClose, onSaved }: { schedule?: Schedule; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [templates, setTemplates] = useState<JobTemplate[]>([]);
  const [inventories, setInventories] = useState<Inventory[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [templateID, setTemplateID] = useState(schedule?.template_id || "");
  const [name, setName] = useState(schedule?.name || "");
  const [enabled, setEnabled] = useState(schedule?.enabled ?? true);
  const [mode, setMode] = useState<TimingMode>(schedule?.schedule_type === "once" ? "once" : schedule ? "custom" : "daily");
  const [cron, setCron] = useState(schedule?.schedule_type === "cron" ? schedule.cron : "0 2 * * *");
  const [timezone, setTimezone] = useState(schedule?.timezone || Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC");
  const [time, setTime] = useState("02:00");
  const [weekday, setWeekday] = useState("1");
  const [monthday, setMonthday] = useState("1");
  const [runAt, setRunAt] = useState(schedule?.run_at ? new Date(schedule.run_at).toISOString().slice(0, 16) : "");
  const [retryEnabled, setRetryEnabled] = useState(schedule?.retry_enabled || false);
  const [retryMax, setRetryMax] = useState(schedule?.retry_max || 2);
  const [retryWait, setRetryWait] = useState(schedule?.retry_wait_seconds || 300);
  const [params, setParams] = useState<Record<string, unknown>>(schedule?.params || {});
  const [options, setOptions] = useState<ScheduleOptions>({
    check: false, diff: false, verbosity: 0, inventory_id: "", environment_id: "", target_hosts: "", target_groups: [],
    ...(schedule?.options || {})
  });
  const [advanced, setAdvanced] = useState(false);

  useEffect(() => {
    Promise.all([
      api<Page<JobTemplate>>("/api/v1/job-templates?page_size=200"),
      api<Page<Inventory>>("/api/v1/inventories?page_size=200"),
      api<{ items: Environment[] }>("/api/v1/environments")
    ]).then(([templateData, inventoryData, envData]) => {
      setTemplates(templateData.items.filter((template) => template.can_schedule));
      setInventories(inventoryData.items);
      setEnvironments(envData.items.filter((environment) => environment.status === "ready"));
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoading(false));
  }, []);

  const selectedTemplate = useMemo(() => templates.find((template) => template.id === templateID), [templates, templateID]);

  useEffect(() => {
    if (!selectedTemplate) return;
    if (!schedule) {
      setName((current) => current || `${selectedTemplate.name} schedule`);
      const initial: Record<string, unknown> = { ...params };
      for (const param of selectedTemplate.params) {
        if (initial[param.key] === undefined && param.default !== undefined && param.default !== null) initial[param.key] = param.default;
      }
      setParams(initial);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedTemplate]);

  const computedCron = useMemo(() => {
    if (mode === "custom") return cron;
    const [hour, minute] = time.split(":").map(Number);
    if (mode === "daily") return `${minute} ${hour} * * *`;
    if (mode === "weekly") return `${minute} ${hour} * * ${weekday}`;
    if (mode === "monthly") return `${minute} ${hour} ${monthday} * *`;
    return cron;
  }, [mode, cron, time, weekday, monthday]);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const body = {
        name,
        template_id: templateID,
        enabled,
        schedule_type: mode === "once" ? "once" : "cron",
        cron: mode === "once" ? "" : computedCron,
        timezone,
        run_at: mode === "once" ? (runAt ? new Date(runAt).toISOString() : "") : "",
        retry_enabled: retryEnabled,
        retry_max: retryMax,
        retry_wait_seconds: retryWait,
        params,
        options
      };
      if (schedule) await api(`/api/v1/schedules/${schedule.id}`, { method: "PATCH", body });
      else await api("/api/v1/schedules", { method: "POST", body });
      toast.push("success", schedule ? "Schedule updated." : "Schedule created.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={schedule ? `Edit ${schedule.name}` : "New schedule"} wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} disabled={!templateID} onClick={() => void submit()}>{schedule ? "Save schedule" : "Create schedule"}</Button></>}>
      {loading ? <Loading /> : (
        <div className="form-grid">
          <div className="form-grid two">
            <Field label="Name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
            <Field label="Job template" required>
              <select className="input" value={templateID} onChange={(e) => setTemplateID(e.target.value)}>
                <option value="">Choose a shared template…</option>
                {templates.map((template) => <option key={template.id} value={template.id}>{template.name} · {template.category}</option>)}
              </select>
            </Field>
          </div>
          <div className="form-grid two">
            <Field label="Timing">
              <select className="input" value={mode} onChange={(e) => setMode(e.target.value as TimingMode)}>
                <option value="daily">Daily</option>
                <option value="weekly">Weekly</option>
                <option value="monthly">Monthly</option>
                <option value="custom">Custom cron</option>
                <option value="once">Once</option>
              </select>
            </Field>
            <Field label="Timezone">
              <input className="input" list="timezones" value={timezone} onChange={(e) => setTimezone(e.target.value)} />
              <datalist id="timezones">{["UTC", "Europe/Berlin", "Europe/London", "America/New_York", "America/Chicago", "America/Los_Angeles", "Asia/Singapore", "Asia/Tokyo", "Australia/Sydney"].map((zone) => <option key={zone} value={zone} />)}</datalist>
            </Field>
          </div>
          {mode !== "once" && mode !== "custom" && (
            <div className="form-grid three">
              <Field label="Time"><input className="input" type="time" value={time} onChange={(e) => setTime(e.target.value)} /></Field>
              {mode === "weekly" && <Field label="Weekday"><select className="input" value={weekday} onChange={(e) => setWeekday(e.target.value)}>{["Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"].map((day, index) => <option key={day} value={index}>{day}</option>)}</select></Field>}
              {mode === "monthly" && <Field label="Day of month"><input className="input" type="number" min={1} max={31} value={monthday} onChange={(e) => setMonthday(e.target.value)} /></Field>}
              <Field label="Cron preview"><code className="cron-preview">{computedCron} ({timezone})</code></Field>
            </div>
          )}
          {mode === "custom" && <Field label="Cron expression" required hint="Five fields: minute hour day-of-month month day-of-week. Example: 0 2 * * 1-5"><input className="input mono" value={cron} onChange={(e) => setCron(e.target.value)} /></Field>}
          {mode === "once" && <Field label="Run at" required hint="Your browser's local time is converted to an absolute timestamp."><input className="input" type="datetime-local" value={runAt} onChange={(e) => setRunAt(e.target.value)} /></Field>}
          <Toggle checked={enabled} onChange={setEnabled} label="Schedule enabled" description="Disabled schedules stay saved but do not queue jobs." />
          <Toggle checked={retryEnabled} onChange={setRetryEnabled} label="Retry after failure" description="Disabled by default because playbooks may already have changed target hosts." />
          {retryEnabled && <div className="form-grid two">
            <Field label="Maximum retries"><input className="input" type="number" min={1} max={10} value={retryMax} onChange={(e) => setRetryMax(Number(e.target.value))} /></Field>
            <Field label="Wait between retries (seconds)"><input className="input" type="number" min={10} max={86400} value={retryWait} onChange={(e) => setRetryWait(Number(e.target.value))} /></Field>
          </div>}
          {selectedTemplate && selectedTemplate.params.length > 0 && (
            <div className="schedule-params">
              <h3>Parameters</h3>
              {selectedTemplate.params.map((param) => (
                <Field key={param.key} label={param.label} required={param.required} hint={param.description}>
                  {param.type === "checkbox" ? (
                    <label className="checkbox-row"><input type="checkbox" checked={Boolean(params[param.key])} onChange={(e) => setParams({ ...params, [param.key]: e.target.checked })} /><span>{param.label}</span></label>
                  ) : param.type === "select" ? (
                    <select className="input" value={String(params[param.key] ?? "")} onChange={(e) => setParams({ ...params, [param.key]: e.target.value })}><option value="">Choose…</option>{param.options?.map((option) => <option key={option}>{option}</option>)}</select>
                  ) : param.type === "textarea" ? (
                    <textarea className="input" rows={3} value={String(params[param.key] ?? "")} onChange={(e) => setParams({ ...params, [param.key]: e.target.value })} />
                  ) : (
                    <input className="input" type={param.type === "number" ? "number" : "text"} value={String(params[param.key] ?? "")} onChange={(e) => setParams({ ...params, [param.key]: param.type === "number" ? Number(e.target.value) : e.target.value })} />
                  )}
                </Field>
              ))}
            </div>
          )}
          <button className="advanced-toggle" onClick={() => setAdvanced((value) => !value)}>Advanced execution options</button>
          {advanced && selectedTemplate && (
            <div className="advanced-panel">
              <div className="form-grid two">
                {selectedTemplate.allow_inventory_override && <Field label="Inventory override"><select className="input" value={options.inventory_id} onChange={(e) => setOptions({ ...options, inventory_id: e.target.value })}><option value="">Default: {selectedTemplate.inventory_name}</option>{inventories.map((inventory) => <option key={inventory.id} value={inventory.id}>{inventory.name}</option>)}</select></Field>}
                {selectedTemplate.allow_environment_override && <Field label="Environment override"><select className="input" value={options.environment_id} onChange={(e) => setOptions({ ...options, environment_id: e.target.value })}><option value="">Default: {selectedTemplate.environment_name}</option>{environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name}</option>)}</select></Field>}
              </div>
              {selectedTemplate.allow_target_override && <Field label="Target override" hint="Leave empty to use the template default."><input className="input" value={options.target_hosts} onChange={(e) => setOptions({ ...options, target_hosts: e.target.value })} placeholder={selectedTemplate.target_hosts} /></Field>}
              <div className="form-grid three">
                <Field label="Verbosity">
                  <select className="input" value={options.verbosity} onChange={(e) => setOptions({ ...options, verbosity: Number(e.target.value) })}>{[0, 1, 2, 3, 4, 5].map((v) => <option key={v} value={v}>-{v === 0 ? "normal" : "v".repeat(v)}</option>)}</select>
                </Field>
                <label className="checkbox-row self-end"><input type="checkbox" checked={options.check} disabled={!selectedTemplate.allow_check_mode} onChange={(e) => setOptions({ ...options, check: e.target.checked })} /><span>Check mode</span></label>
                <label className="checkbox-row self-end"><input type="checkbox" checked={options.diff} disabled={!selectedTemplate.allow_diff_mode} onChange={(e) => setOptions({ ...options, diff: e.target.checked })} /><span>Diff mode</span></label>
              </div>
            </div>
          )}
          {error && <div className="form-error">{error}</div>}
          {selectedTemplate && <div className="run-footnote">Scheduled jobs use the same persistent queue and execution engine as manual runs.</div>}
        </div>
      )}
    </Modal>
  );
}
