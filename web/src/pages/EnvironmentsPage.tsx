import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import {
  ArrowRight,
  CheckCircle2,
  Cpu,
  Download,
  HardDrive,
  Plus,
  RefreshCw,
  ShieldCheck,
  Trash2
} from "lucide-react";
import { api, errorMessage } from "../api";
import type { AnsibleRelease, Environment, PythonRelease, PythonVersion, Task } from "../types";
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
  StatusBadge,
  useToast
} from "../components/ui";
import { TaskProgress } from "../components/TaskProgress";

export function EnvironmentsPage() {
  const navigate = useNavigate();
  const toast = useToast();
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [python, setPython] = useState<PythonVersion[]>([]);
  const [availablePython, setAvailablePython] = useState<PythonRelease[]>([]);
  const [upstreamError, setUpstreamError] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [tab, setTab] = useState<"environments" | "python">("environments");
  const [newEnvOpen, setNewEnvOpen] = useState(false);
  const [pythonInstall, setPythonInstall] = useState<Task | null>(null);
  const [installingSeries, setInstallingSeries] = useState("");
  const [deletePython, setDeletePython] = useState<PythonVersion | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [envResponse, pythonResponse] = await Promise.all([
        api<{ items: Environment[] }>("/api/v1/environments"),
        api<{ installed: PythonVersion[] }>("/api/v1/python")
      ]);
      setEnvironments(envResponse.items);
      setPython(pythonResponse.installed);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
    try {
      const available = await api<{ items: PythonRelease[] }>("/api/v1/python/available");
      setAvailablePython(available.items);
      setUpstreamError("");
    } catch (e) {
      setUpstreamError(errorMessage(e));
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const installPython = async (release: PythonRelease) => {
    setInstallingSeries(release.series);
    try {
      const response = await api<{ task: Task }>("/api/v1/python/install", { method: "POST", body: { series: release.series, version: release.version } });
      setPythonInstall(response.task);
    } catch (e) {
      toast.push("error", errorMessage(e));
      setInstallingSeries("");
    }
  };

  if (loading && environments.length === 0 && python.length === 0) return <Loading />;

  return (
    <div className="page">
      <PageHeader
        title="Environments & Python"
        subtitle="Portable interpreters and fully isolated Ansible runtimes. The system Python is never touched."
        actions={<Button variant="primary" icon={<Plus size={16} />} onClick={() => setNewEnvOpen(true)}>New environment</Button>}
      />
      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      <div className="tabs">
        <button className={tab === "environments" ? "active" : ""} onClick={() => setTab("environments")}><HardDrive size={15} /> Execution environments <span className="tab-count">{environments.length}</span></button>
        <button className={tab === "python" ? "active" : ""} onClick={() => setTab("python")}><Cpu size={15} /> Python runtime <span className="tab-count">{python.length}</span></button>
      </div>
      {tab === "environments" ? (
        environments.length === 0 ? (
          <EmptyState icon={<HardDrive size={28} />} title="No execution environments" description="Install a portable Python, then create an environment with ansible-core and Ansible Runner." action={<Button variant="primary" onClick={() => setNewEnvOpen(true)}>Create environment</Button>} />
        ) : (
          <div className="environment-grid">
            {environments.map((environment) => (
              <article key={environment.id} className="environment-card">
                <div className="environment-card-head">
                  <div><h3>{environment.name}</h3><p>{environment.description || "No description"}</p></div>
                  <StatusBadge status={environment.status} />
                </div>
                {environment.build_error && <div className="inline-error">{environment.build_error}</div>}
                <div className="environment-specs">
                  <div><span>Python</span><strong>{environment.python_version}</strong></div>
                  <div><span>Ansible</span><strong>{environment.ansible_version}</strong></div>
                  <div><span>Runner</span><strong>{environment.runner_version || "—"}</strong></div>
                  <div><span>Packages</span><strong>{environment.packages.length}</strong></div>
                </div>
                <div className="environment-foot">
                  <span className="subtle">Updated {formatDate(environment.updated_at)}</span>
                  <Button size="sm" variant="secondary" onClick={() => navigate(`/environments/${environment.id}`)}>Manage <ArrowRight size={14} /></Button>
                </div>
              </article>
            ))}
          </div>
        )
      ) : (
        <div className="runtime-layout">
          <Card>
            <div className="card-heading"><div><h2>Installed interpreters</h2><p>Stored inside the data directory with exact patch metadata.</p></div><Button size="sm" variant="ghost" icon={<RefreshCw size={14} />} onClick={() => void load()}>Refresh</Button></div>
            {python.length === 0 ? <EmptyState icon={<Cpu size={26} />} title="No portable Python installed" description="Choose a version from the available releases." /> : (
              <div className="table-wrap">
                <table className="table">
                  <thead><tr><th>Version</th><th>Status</th><th>Environments</th><th>Installed</th><th /></tr></thead>
                  <tbody>
                    {python.map((item) => (
                      <tr key={item.id}>
                        <td><strong>Python {item.version}</strong><div className="subtle">{item.series} · {formatBytes(item.size_bytes)}</div>{item.error && <div className="inline-error">{item.error}</div>}</td>
                        <td><StatusBadge status={item.status} /></td>
                        <td>{item.environment_count}</td>
                        <td>{formatDate(item.installed_at)}</td>
                        <td>
                          <div className="row-actions">
                            <Button size="sm" variant="ghost" icon={<ShieldCheck size={14} />} onClick={async () => {
                              try { await api(`/api/v1/python/${item.id}/validate`, { method: "POST" }); toast.push("success", "Python installation validated."); void load(); } catch (e) { toast.push("error", errorMessage(e)); }
                            }}>Validate</Button>
                            <button className="icon-btn" title="Remove Python" onClick={() => setDeletePython(item)}><Trash2 size={15} /></button>
                          </div>
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
          <Card>
            <div className="card-heading"><div><h2>Available releases</h2><p>python-build-standalone for this Linux architecture.</p></div></div>
            {upstreamError ? <ErrorBanner message={upstreamError} onRetry={() => void load()} /> : (
              <div className="release-list">
                {availablePython.map((release) => (
                  <div key={release.series + release.version} className="release-row">
                    <div><strong>Python {release.series}</strong><span>Patch {release.version} · {formatBytes(release.size)} · SHA-256</span></div>
                    {release.installed ? <span className="installed-label"><CheckCircle2 size={15} /> Installed</span> : (
                      <Button size="sm" variant="secondary" icon={<Download size={14} />} loading={installingSeries === release.series} onClick={() => void installPython(release)}>Install</Button>
                    )}
                  </div>
                ))}
                {availablePython.length === 0 && <Loading label="Querying releases…" />}
              </div>
            )}
          </Card>
        </div>
      )}
      {newEnvOpen && <EnvironmentModal python={python} onClose={() => setNewEnvOpen(false)} onCreated={() => { setNewEnvOpen(false); void load(); navigate("/environments"); }} />}
      {pythonInstall && (
        <Modal open onClose={() => setPythonInstall(null)} title="Installing portable Python" footer={<Button variant="ghost" onClick={() => setPythonInstall(null)}>Close</Button>}>
          <TaskProgress taskId={pythonInstall.id} initial={pythonInstall} onDone={(task) => {
            if (task.status === "success") { toast.push("success", "Python installed."); void load(); }
            setInstallingSeries("");
            setPythonInstall(null);
          }} />
        </Modal>
      )}
      {deletePython && (
        <ConfirmDialog
          open
          title={`Remove Python ${deletePython.version}?`}
          message={deletePython.environment_count > 0 ? "This interpreter is used by an execution environment and cannot be removed until those environments are deleted." : "The interpreter files will be deleted from the data directory."}
          onCancel={() => setDeletePython(null)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/python/${deletePython.id}`, { method: "DELETE" });
              toast.push("success", "Python removed.");
              setDeletePython(null);
              void load();
            } catch (e) {
              toast.push("error", errorMessage(e));
              setDeletePython(null);
            }
          }}
        />
      )}
    </div>
  );
}

function EnvironmentModal({ python, onClose, onCreated }: { python: PythonVersion[]; onClose: () => void; onCreated: () => void }) {
  const toast = useToast();
  const [versions, setVersions] = useState<AnsibleRelease[]>([]);
  const [loadingVersions, setLoadingVersions] = useState(true);
  const [form, setForm] = useState({ name: "", description: "", python_version_id: "", ansible_version: "", runner_version: "" });
  const [task, setTask] = useState<Task | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const readyPython = python.filter((item) => item.status === "installed" || item.status === "partial");

  useEffect(() => {
    if (readyPython[0]) setForm((current) => ({ ...current, python_version_id: readyPython[0].id }));
    api<{ items: AnsibleRelease[] }>("/api/v1/ansible/available").then((response) => {
      setVersions(response.items);
      if (response.items[0]) setForm((current) => ({ ...current, ansible_version: response.items[0].version }));
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoadingVersions(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const create = async () => {
    setBusy(true);
    setError("");
    try {
      const response = await api<{ task: Task }>("/api/v1/environments", { method: "POST", body: form });
      setTask(response.task);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="New execution environment" wide footer={task ? <Button variant="ghost" onClick={onClose}>Close</Button> : <><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" disabled={!form.python_version_id || !form.ansible_version} loading={busy} onClick={() => void create()}>Create environment</Button></>}>
      {task ? (
        <TaskProgress taskId={task.id} initial={task} onDone={(result) => {
          if (result.status === "success") { toast.push("success", "Environment ready."); onCreated(); }
        }} />
      ) : (
        <div className="form-grid">
          {readyPython.length === 0 && <div className="info-box">No installed Python interpreter. Install one on the Python runtime tab first.</div>}
          <div className="form-grid two">
            <Field label="Name" required><input className="input" autoFocus value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
            <Field label="Description"><input className="input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></Field>
            <Field label="Python interpreter" required>
              <select className="input" value={form.python_version_id} onChange={(e) => setForm({ ...form, python_version_id: e.target.value })}>
                {readyPython.map((item) => <option key={item.id} value={item.id}>Python {item.version}</option>)}
              </select>
            </Field>
            <Field label="ansible-core" required>
              <select className="input" value={form.ansible_version} onChange={(e) => setForm({ ...form, ansible_version: e.target.value })} disabled={loadingVersions}>
                {versions.map((version) => <option key={version.version} value={version.version}>{version.version}{version.requires_python ? ` · ${version.requires_python}` : ""}</option>)}
              </select>
            </Field>
          </div>
          <Field label="Ansible Runner version" hint="Leave empty to install the latest compatible release."><input className="input" value={form.runner_version} onChange={(e) => setForm({ ...form, runner_version: e.target.value })} /></Field>
          <div className="info-box">Creating an environment installs ansible-core, ansible-runner and dependencies into its own virtual environment. This can take a few minutes.</div>
          {error && <div className="form-error">{error}</div>}
        </div>
      )}
    </Modal>
  );
}
