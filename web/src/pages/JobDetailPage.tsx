import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import {
  AlertTriangle,
  ArrowLeft,
  Ban,
  Check,
  ChevronDown,
  ClipboardCopy,
  Download,
  ExternalLink,
  Filter,
  PlayCircle,
  Search,
  Server,
  TerminalSquare,
  X
} from "lucide-react";
import { api, downloadFile, errorMessage } from "../api";
import type { Job, JobEvent, JobEventsResponse } from "../types";
import {
  Button,
  Card,
  CopyButton,
  ErrorBanner,
  formatDate,
  formatDuration,
  formatRelative,
  Loading,
  StatusBadge,
  useToast
} from "../components/ui";

type Tab = "console" | "structured" | "recap";

export function JobDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const toast = useToast();
  const [job, setJob] = useState<Job | null>(null);
  const [events, setEvents] = useState<JobEvent[]>([]);
  const [loading, setLoading] = useState(true);
  const [eventsLoading, setEventsLoading] = useState(true);
  const [error, setError] = useState("");
  const [connection, setConnection] = useState<"connecting" | "live" | "reconnecting" | "closed">("connecting");
  const [tab, setTab] = useState<Tab>("console");
  const [autoScroll, setAutoScroll] = useState(true);
  const [hostFilter, setHostFilter] = useState("");
  const [taskFilter, setTaskFilter] = useState("");
  const [statusFilter, setStatusFilter] = useState("");
  const [search, setSearch] = useState("");
  const [errorsOnly, setErrorsOnly] = useState(false);
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [confirmCancel, setConfirmCancel] = useState(false);
  const [canceling, setCanceling] = useState(false);
  const [now, setNow] = useState(Date.now());
  const bottomRef = useRef<HTMLDivElement>(null);
  const eventSourceRef = useRef<EventSource | null>(null);
  const lastSeqRef = useRef(0);

  const active = job ? ["queued", "starting", "running"].includes(job.status) : false;

  const loadJob = useCallback(async () => {
    try {
      const data = await api<Job>(`/api/v1/jobs/${id}`);
      setJob(data);
      setError("");
      return data;
    } catch (e) {
      setError(errorMessage(e));
      return null;
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => {
    void loadJob();
  }, [loadJob]);

  useEffect(() => {
    if (!active) return;
    const timer = window.setInterval(() => void loadJob(), 4000);
    return () => window.clearInterval(timer);
  }, [active, loadJob]);

  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(timer);
  }, []);

  useEffect(() => {
    let cancelled = false;
    async function loadAllEvents() {
      setEventsLoading(true);
      const all: JobEvent[] = [];
      let after = 0;
      let safety = 0;
      try {
        while (!cancelled && safety < 50) {
          safety++;
          const response = await api<JobEventsResponse>(`/api/v1/jobs/${id}/events?after=${after}&limit=2000`);
          for (const event of response.items) {
            if (!all.some((entry) => entry.seq === event.seq)) all.push(event);
          }
          after = Math.max(after, response.last_seq, response.items.at(-1)?.seq || 0);
          if (!response.has_more) break;
        }
        if (!cancelled) {
          all.sort((a, b) => a.seq - b.seq);
          setEvents(all);
          lastSeqRef.current = after;
          connect();
        }
      } catch (e) {
        if (!cancelled) setError(errorMessage(e));
      } finally {
        if (!cancelled) setEventsLoading(false);
      }
    }

    function connect() {
      eventSourceRef.current?.close();
      const source = new EventSource(`/api/v1/jobs/${id}/events/stream?after=${lastSeqRef.current}`);
      eventSourceRef.current = source;
      setConnection("connecting");
      source.addEventListener("ansible", (rawEvent) => {
        const payload = JSON.parse((rawEvent as MessageEvent).data) as JobEvent;
        if (payload.seq <= lastSeqRef.current) return;
        lastSeqRef.current = payload.seq;
        setEvents((current) => (current.some((entry) => entry.seq === payload.seq) ? current : [...current, payload]));
        setConnection("live");
      });
      source.onopen = () => setConnection("live");
      source.addEventListener("done", () => {
        setConnection("closed");
        source.close();
        void loadJob();
      });
      source.onerror = () => {
        if (source.readyState === EventSource.CLOSED) setConnection("closed");
        else setConnection("reconnecting");
      };
    }

    void loadAllEvents();
    return () => {
      cancelled = true;
      eventSourceRef.current?.close();
      eventSourceRef.current = null;
    };
  }, [id, loadJob]);

  useEffect(() => {
    if (autoScroll && tab === "console") {
      bottomRef.current?.scrollIntoView({ behavior: "smooth", block: "end" });
    }
  }, [events.length, autoScroll, tab]);

  const availableHosts = useMemo(() => {
    const set = new Set<string>(job?.hosts || []);
    for (const event of events) if (event.host) set.add(event.host);
    return [...set].sort();
  }, [events, job?.hosts]);

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return events.filter((event) => {
      if (hostFilter && event.host !== hostFilter) return false;
      if (taskFilter && !`${event.task} ${event.play}`.toLowerCase().includes(taskFilter.toLowerCase())) return false;
      if (statusFilter && event.status !== statusFilter) return false;
      if (errorsOnly && !["failed", "unreachable"].includes(event.status)) return false;
      if (q && !`${event.stdout} ${event.task} ${event.host} ${event.play} ${event.kind}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [events, hostFilter, taskFilter, statusFilter, errorsOnly, search]);

  const consoleText = useMemo(() => filtered.map(consoleEventText).filter(Boolean).join("\n"), [filtered]);
  const errorCount = useMemo(() => events.filter((event) => ["failed", "unreachable"].includes(event.status)).length, [events]);

  const cancel = async () => {
    setCanceling(true);
    try {
      await api(`/api/v1/jobs/${id}/cancel`, { method: "POST" });
      toast.push("info", "Cancellation requested.");
      setConfirmCancel(false);
      await loadJob();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setCanceling(false);
    }
  };

  const copy = async () => {
    await navigator.clipboard.writeText(consoleText);
    toast.push("success", "Console output copied.");
  };

  const elapsed = job ? (() => {
    const start = new Date(job.started_at || job.queued_at).getTime();
    const end = job.finished_at ? new Date(job.finished_at).getTime() : now;
    return Math.max(0, (end - start) / 1000);
  })() : 0;

  if (loading) return <Loading label="Loading execution…" />;
  if (error && !job) return <ErrorBanner message={error} onRetry={() => void loadJob()} />;
  if (!job) return null;

  return (
    <div className="page job-detail">
      <button className="back-link" onClick={() => navigate(-1)}><ArrowLeft size={15} /> Back</button>
      <div className="job-detail-header">
        <div className="job-title-block">
          <div className="job-title-row">
            <StatusBadge status={job.status} />
            <h1>{job.name}</h1>
          </div>
          <div className="job-meta-line">
            <span>Job <code>{job.id.slice(0, 12)}</code> <CopyButton text={job.id} label="" /></span>
            {job.template_id && <Link to={`/templates/${job.template_id}`}>{job.template_name || "Template"} <ExternalLink size={12} /></Link>}
            <span>Started {formatDate(job.started_at || job.queued_at)}</span>
            <span>{active ? `Running for ${formatDuration(elapsed)}` : `Duration ${formatDuration(job.duration_seconds)}`}</span>
            <span className={`connection connection-${connection}`}>{connection === "live" ? "Live" : connection === "reconnecting" ? "Reconnecting" : connection === "closed" ? "Finished" : "Connecting"}</span>
          </div>
        </div>
        <div className="job-actions">
          <Button variant="secondary" icon={<Download size={15} />} onClick={() => void downloadFile(`/api/v1/jobs/${job.id}/log`, `${job.name}.log`).catch((e) => toast.push("error", errorMessage(e)))}>Log</Button>
          {job.can_cancel && <Button variant="danger" icon={<Ban size={15} />} onClick={() => setConfirmCancel(true)}>Cancel</Button>}
        </div>
      </div>

      {job.error && (
        <div className="job-error-banner">
          <AlertTriangle size={17} />
          <div><strong>Execution note</strong><span>{job.error}</span></div>
        </div>
      )}

      <div className="job-layout">
        <div className="job-main">
          <Card className="console-card">
            <div className="console-toolbar">
              <div className="tabs compact-tabs">
                <button className={tab === "console" ? "active" : ""} onClick={() => setTab("console")}><TerminalSquare size={15} /> Console</button>
                <button className={tab === "structured" ? "active" : ""} onClick={() => setTab("structured")}><Filter size={15} /> Events</button>
                <button className={tab === "recap" ? "active" : ""} onClick={() => setTab("recap")}>Recap</button>
              </div>
              <div className="console-actions">
                <label className="checkbox-row small"><input type="checkbox" checked={autoScroll} onChange={(event) => setAutoScroll(event.target.checked)} /><span>Auto-scroll</span></label>
                <Button size="sm" variant="ghost" icon={<ClipboardCopy size={14} />} onClick={() => void copy()}>Copy</Button>
                <Button size="sm" variant="ghost" icon={<Filter size={14} />} onClick={() => setFiltersOpen((value) => !value)}>
                  Filters {errorCount > 0 && <em className="error-count">{errorCount}</em>}
                </Button>
              </div>
            </div>
            {filtersOpen && (
              <div className="console-filters">
                <div className="input-with-icon"><Search size={14} /><input className="input compact" placeholder="Search output…" value={search} onChange={(e) => setSearch(e.target.value)} /></div>
                <select className="input compact" value={hostFilter} onChange={(e) => setHostFilter(e.target.value)}>
                  <option value="">All hosts</option>
                  {availableHosts.map((host) => <option key={host} value={host}>{host}</option>)}
                </select>
                <select className="input compact" value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)}>
                  <option value="">All results</option>
                  {["ok", "changed", "failed", "unreachable", "skipped"].map((status) => <option key={status} value={status}>{status}</option>)}
                </select>
                <input className="input compact" placeholder="Task filter…" value={taskFilter} onChange={(e) => setTaskFilter(e.target.value)} />
                <label className="checkbox-row small"><input type="checkbox" checked={errorsOnly} onChange={(e) => setErrorsOnly(e.target.checked)} /><span>Errors only</span></label>
                {(search || hostFilter || statusFilter || taskFilter || errorsOnly) && (
                  <button className="text-button" onClick={() => { setSearch(""); setHostFilter(""); setStatusFilter(""); setTaskFilter(""); setErrorsOnly(false); }}><X size={13} /> Clear</button>
                )}
              </div>
            )}
            {eventsLoading ? <Loading label="Loading captured events…" /> : tab === "console" ? (
              <div className="console-output">
                {filtered.length === 0 ? (
                  <div className="console-placeholder">
                    {active ? <><span className="pulse-dot" /> Waiting for Ansible output…</> : "No events match these filters."}
                  </div>
                ) : (
                  filtered.map((event) => <ConsoleEvent key={event.seq} event={event} />)
                )}
                <div ref={bottomRef} />
              </div>
            ) : tab === "structured" ? (
              <div className="structured-events">
                <div className="table-wrap">
                  <table className="table compact-table">
                    <thead><tr><th>#</th><th>Time</th><th>Result</th><th>Host</th><th>Task</th><th>Output</th></tr></thead>
                    <tbody>
                      {filtered.map((event) => (
                        <tr key={event.seq} className={event.status === "failed" || event.status === "unreachable" ? "row-error" : ""}>
                          <td className="mono">{event.seq}</td>
                          <td className="mono">{new Date(event.timestamp).toLocaleTimeString()}</td>
                          <td>{event.status ? <StatusBadge status={event.status} /> : <span className="subtle">{event.kind.replace("playbook_on_", "")}</span>}</td>
                          <td className="mono">{event.host || "—"}</td>
                          <td>{event.task || event.play || "—"}</td>
                          <td><pre className="event-inline-output">{event.stdout || ""}</pre></td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {filtered.length === 0 && <div className="console-placeholder">No matching structured events.</div>}
              </div>
            ) : (
              <RecapView job={job} />
            )}
          </Card>
        </div>
        <aside className="job-side">
          <Card>
            <h2>Execution</h2>
            <dl className="detail-list">
              <div><dt>Playbook</dt><dd><code>{job.playbook_entrypoint}</code></dd></div>
              <div><dt>Project</dt><dd>{job.project_name || "—"}</dd></div>
              <div><dt>Inventory</dt><dd>{job.inventory_name || "—"}</dd></div>
              <div><dt>Environment</dt><dd>{job.environment_name || "—"}</dd></div>
              <div><dt>Python</dt><dd>{String(job.environment_snapshot?.python_version || "—")}</dd></div>
              <div><dt>Ansible</dt><dd>{String(job.environment_snapshot?.ansible_version || "—")}</dd></div>
              <div><dt>Commit</dt><dd><code>{job.project_commit ? job.project_commit.slice(0, 10) : "—"}</code></dd></div>
              <div><dt>Inventory version</dt><dd>v{job.inventory_version}</dd></div>
              <div><dt>Requested by</dt><dd>{job.created_by_name || "Scheduler"}</dd></div>
              <div><dt>Timeout</dt><dd>{formatDuration(job.timeout_seconds)}</dd></div>
              <div><dt>Exit code</dt><dd>{job.exit_code ?? "—"}</dd></div>
            </dl>
          </Card>
          <Card>
            <h2>Targets <span className="count-badge">{job.hosts.length || job.targets.length}</span></h2>
            <p className="subtle mono">{job.target_pattern}</p>
            <div className="target-chips">
              {(job.hosts.length ? job.hosts : job.targets).map((host) => <span key={host} className="chip"><Server size={12} />{host}</span>)}
            </div>
          </Card>
          {Object.keys(job.extra_vars).length > 0 && (
            <Card>
              <h2>Extra variables</h2>
              <pre className="variables-preview">{JSON.stringify(job.extra_vars, null, 2)}</pre>
            </Card>
          )}
        </aside>
      </div>
      {confirmCancel && (
        <div className="modal-backdrop">
          <div className="modal"><div className="modal-header"><h2>Cancel this job?</h2></div><div className="modal-body"><p>The Ansible process tree will be terminated. Already applied changes on target hosts are not automatically reverted.</p></div><div className="modal-footer"><Button variant="ghost" onClick={() => setConfirmCancel(false)}>Keep running</Button><Button variant="danger" loading={canceling} onClick={() => void cancel()}>Cancel job</Button></div></div>
        </div>
      )}
    </div>
  );
}

function consoleEventText(event: JobEvent): string {
  if (event.kind === "playbook_on_play_start") return `PLAY [${event.play || "unnamed"}]`;
  if (event.kind === "playbook_on_task_start") return `TASK [${event.task || "unnamed"}]${event.host ? ` · ${event.host}` : ""}`;
  if (event.kind === "playbook_on_stats") return "PLAY RECAP";
  if (!event.stdout && !event.status) return "";
  const prefix = [event.host, event.status].filter(Boolean).join(" ");
  return prefix ? `${prefix} | ${event.stdout || event.kind}` : (event.stdout || event.kind);
}

function ConsoleEvent({ event }: { event: JobEvent }) {  if (event.kind === "playbook_on_play_start") {
    return <div className="console-play">PLAY [{event.play || "unnamed"}]</div>;
  }
  if (event.kind === "playbook_on_task_start") {
    return <div className="console-task">TASK [{event.task || "unnamed"}] {event.host ? <em>· {event.host}</em> : null}</div>;
  }
  if (event.kind === "playbook_on_stats") {
    return <div className="console-stats">PLAY RECAP</div>;
  }
  if (!event.stdout && !event.status) {
    return null;
  }
  const failed = event.status === "failed" || event.status === "unreachable";
  return (
    <div className={`console-line ${failed ? "failed" : ""} ${event.status === "skipped" ? "skipped" : ""}`}>
      <span className="console-time">{new Date(event.timestamp).toLocaleTimeString()}</span>
      {event.status && <span className={`console-status status-${event.status}`}>{event.status}</span>}
      {event.host && <span className="console-host">{event.host}</span>}
      <pre>{event.stdout || event.kind}</pre>
    </div>
  );
}

function RecapView({ job }: { job: Job }) {
  const recap = job.recap || {};
  const keys = ["ok", "changed", "failures", "unreachable", "skipped", "rescued", "ignored"];
  const hosts = new Set<string>();
  for (const key of keys) {
    const map = recap[key];
    if (map && typeof map === "object") Object.keys(map as Record<string, unknown>).forEach((host) => hosts.add(host));
  }
  if (hosts.size === 0) {
    return <div className="console-placeholder">{job.status === "running" || job.status === "queued" ? "Recap will be available when the play ends." : "No play recap was captured for this execution."}</div>;
  }
  return (
    <div className="recap-view">
      <table className="table compact-table">
        <thead><tr><th>Host</th>{keys.map((key) => <th key={key}>{key}</th>)}</tr></thead>
        <tbody>
          {[...hosts].sort().map((host) => (
            <tr key={host}><td className="mono">{host}</td>{keys.map((key) => {
              const map = recap[key] as Record<string, unknown> | undefined;
              const value = map?.[host];
              return <td key={key} className={Number(value) > 0 && (key === "failures" || key === "unreachable") ? "cell-error" : ""}>{typeof value === "number" ? value : "—"}</td>;
            })}</tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
