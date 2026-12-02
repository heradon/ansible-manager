import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import {
  ArrowLeft,
  Boxes,
  Download,
  PackageSearch,
  RefreshCw,
  RotateCcw,
  Save,
  ShieldCheck,
  Trash2,
  Upload,
  Wrench
} from "lucide-react";
import { api, downloadFile, errorMessage, qs } from "../api";
import type { AnsibleRelease, Environment, OutdatedPackage, Package, PythonVersion, Snapshot, Task } from "../types";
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
import { GalaxyPanel } from "../components/GalaxyPanel";
import { TaskProgress } from "../components/TaskProgress";

type Tab = "packages" | "galaxy" | "snapshots" | "updates";

export function EnvironmentDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const toast = useToast();
  const [environment, setEnvironment] = useState<Environment | null>(null);
  const [snapshots, setSnapshots] = useState<Snapshot[]>([]);
  const [tab, setTab] = useState<Tab>("packages");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [task, setTask] = useState<Task | null>(null);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [rebuildOpen, setRebuildOpen] = useState(false);
  const [rollback, setRollback] = useState<Snapshot | null>(null);
  const [installOpen, setInstallOpen] = useState(false);
  const [removePkg, setRemovePkg] = useState<Package | null>(null);
  const [editOpen, setEditOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await api<{ environment: Environment; snapshots: Snapshot[] }>(`/api/v1/environments/${id}`);
      setEnvironment(response.environment);
      setSnapshots(response.snapshots || []);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => { void load(); }, [load]);

  const validate = async () => {
    setBusy(true);
    try {
      const response = await api<{ details: Record<string, string> }>(`/api/v1/environments/${id}/validate`, { method: "POST" });
      toast.push("success", `Environment valid: ${response.details.ansible || "ansible-core"}`);
      void load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  if (loading) return <Loading label="Loading environment…" />;
  if (error && !environment) return <ErrorBanner message={error} onRetry={() => void load()} />;
  if (!environment) return null;

  return (
    <div className="page">
      <button className="back-link" onClick={() => navigate("/environments")}><ArrowLeft size={15} /> Environments</button>
      <PageHeader
        title={environment.name}
        subtitle={<>{environment.description || "Isolated Ansible runtime"} · Python {environment.python_version} · Ansible {environment.ansible_version}</>}
        actions={
          <>
            <Button variant="ghost" icon={<Download size={15} />} onClick={() => void downloadFile(`/api/v1/environments/${id}/log`, `environment-${id}.log`).catch((e) => toast.push("error", errorMessage(e)))}>Build log</Button>
            <Button variant="secondary" icon={<ShieldCheck size={15} />} loading={busy} onClick={() => void validate()}>Validate</Button>
            <Button variant="secondary" icon={<Wrench size={15} />} onClick={() => setEditOpen(true)}>Edit</Button>
            <Button variant="secondary" icon={<Wrench size={15} />} onClick={() => setRebuildOpen(true)}>Rebuild</Button>
            <Button variant="danger" icon={<Trash2 size={15} />} onClick={() => setDeleteOpen(true)}>Delete</Button>
          </>
        }
      />
      {environment.build_error && <ErrorBanner message={environment.build_error} />}
      <div className="detail-banner">
        <StatusBadge status={environment.status} />
        <span>Runner {environment.runner_version || "—"}</span>
        <span>{environment.packages.length} Python packages</span>
        <span>{environment.galaxy_collections.length} collections · {environment.galaxy_roles.length} roles</span>
        <span>Validated {environment.validated_at ? formatDate(environment.validated_at) : "never"}</span>
      </div>
      <div className="tabs">
        <button className={tab === "packages" ? "active" : ""} onClick={() => setTab("packages")}><Boxes size={15} /> Python packages</button>
        <button className={tab === "galaxy" ? "active" : ""} onClick={() => setTab("galaxy")}><PackageSearch size={15} /> Galaxy</button>
        <button className={tab === "snapshots" ? "active" : ""} onClick={() => setTab("snapshots")}><RotateCcw size={15} /> Snapshots</button>
        <button className={tab === "updates" ? "active" : ""} onClick={() => setTab("updates")}><RefreshCw size={15} /> Updates</button>
      </div>
      {tab === "packages" && (
        <PackagesPanel
          environment={environment}
          onChanged={() => void load()}
          onInstall={() => setInstallOpen(true)}
          onRemove={setRemovePkg}
        />
      )}
      {tab === "galaxy" && <GalaxyPanel environment={environment} />}
      {tab === "snapshots" && <SnapshotsPanel snapshots={snapshots} onRollback={setRollback} />}
      {tab === "updates" && <UpdatesPanel environment={environment} onReload={() => void load()} />}
      {task && (
        <Modal open onClose={() => setTask(null)} title="Environment operation" footer={<Button variant="ghost" onClick={() => setTask(null)}>Close</Button>}>
          <TaskProgress taskId={task.id} initial={task} onDone={(result) => {
            if (result.status === "success") { toast.push("success", "Environment operation completed."); void load(); }
            setTask(null);
          }} />
        </Modal>
      )}
      {deleteOpen && (
        <ConfirmDialog
          open
          title="Delete execution environment?"
          message="The virtual environment and all installed packages will be deleted. Active jobs must finish first."
          onCancel={() => setDeleteOpen(false)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/environments/${id}`, { method: "DELETE" });
              toast.push("success", "Environment deleted.");
              navigate("/environments");
            } catch (e) {
              toast.push("error", errorMessage(e));
              setDeleteOpen(false);
            }
          }}
        />
      )}
      {rebuildOpen && (
        <ConfirmDialog
          open
          title="Rebuild environment?"
          message="A fresh venv will be created from the stored definition and additional packages. Galaxy content is preserved. Running jobs block this operation."
          confirmLabel="Rebuild"
          onCancel={() => setRebuildOpen(false)}
          onConfirm={async () => {
            try {
              const response = await api<{ task: Task }>(`/api/v1/environments/${id}/rebuild`, { method: "POST" });
              setRebuildOpen(false);
              setTask(response.task);
            } catch (e) {
              toast.push("error", errorMessage(e));
              setRebuildOpen(false);
            }
          }}
        />
      )}
      {rollback && (
        <ConfirmDialog
          open
          title={`Roll back to ${rollback.label || rollback.created_at}?`}
          message="Python packages and/or Galaxy content are restored from the stored offline snapshot. Existing jobs are blocked while this runs."
          confirmLabel="Roll back"
          onCancel={() => setRollback(null)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/environments/${id}/snapshots/${rollback.id}/rollback`, { method: "POST" });
              toast.push("success", "Dependency snapshot restored.");
              setRollback(null);
              void load();
            } catch (e) {
              toast.push("error", errorMessage(e));
              setRollback(null);
            }
          }}
        />
      )}
      {installOpen && <InstallPackagesModal environment={environment} onClose={() => setInstallOpen(false)} onDone={() => { setInstallOpen(false); void load(); }} />}
      {editOpen && <EditEnvironmentModal environment={environment} onClose={() => setEditOpen(false)} onTask={(nextTask) => { setEditOpen(false); setTask(nextTask); void load(); }} onSaved={() => { setEditOpen(false); void load(); }} />}
      {removePkg && (
        <ConfirmDialog
          open
          title={`Remove ${removePkg.name}?`}
          message="A dependency snapshot is created before removal, so the change can be rolled back offline."
          onCancel={() => setRemovePkg(null)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/environments/${id}/packages/remove`, { method: "POST", body: { name: removePkg.name } });
              toast.push("success", "Package removed.");
              setRemovePkg(null);
              void load();
            } catch (e) {
              toast.push("error", errorMessage(e));
              setRemovePkg(null);
            }
          }}
        />
      )}
    </div>
  );
}

function EditEnvironmentModal({ environment, onClose, onTask, onSaved }: { environment: Environment; onClose: () => void; onTask: (task: Task) => void; onSaved: () => void }) {
  const toast = useToast();
  const [python, setPython] = useState<PythonVersion[]>([]);
  const [versions, setVersions] = useState<AnsibleRelease[]>([]);
  const [form, setForm] = useState({
    name: environment.name, description: environment.description, python_version_id: environment.python_version_id,
    ansible_version: environment.ansible_version, runner_version: environment.runner_version
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    Promise.all([
      api<{ installed: PythonVersion[] }>("/api/v1/python"),
      api<{ items: AnsibleRelease[] }>("/api/v1/ansible/available")
    ]).then(([pythonData, ansibleData]) => {
      setPython(pythonData.installed);
      setVersions(ansibleData.items);
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoading(false));
  }, []);

  return (
    <Modal open onClose={onClose} title={`Edit ${environment.name}`} wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        const response = await api<{ task?: Task }>(`/api/v1/environments/${environment.id}`, { method: "PATCH", body: form });
        toast.push("success", response.task ? "Rebuild started." : "Environment updated.");
        if (response.task) onTask(response.task); else onSaved();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Save environment</Button></>}>
      {loading ? <Loading /> : (
        <div className="form-grid">
          <div className="form-grid two">
            <Field label="Name" required><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
            <Field label="Description"><input className="input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></Field>
            <Field label="Python version" required>
              <select className="input" value={form.python_version_id} onChange={(e) => setForm({ ...form, python_version_id: e.target.value })}>
                {python.filter((item) => item.status === "installed" || item.status === "partial").map((item) => <option key={item.id} value={item.id}>Python {item.version}</option>)}
              </select>
            </Field>
            <Field label="ansible-core version" required>
              <select className="input" value={form.ansible_version} onChange={(e) => setForm({ ...form, ansible_version: e.target.value })}>
                {versions.map((version) => <option key={version.version} value={version.version}>{version.version}{version.requires_python ? ` · ${version.requires_python}` : ""}</option>)}
              </select>
            </Field>
          </div>
          <Field label="Ansible Runner version" hint="Leave as is to keep the installed runner, or enter an exact version."><input className="input" value={form.runner_version} onChange={(e) => setForm({ ...form, runner_version: e.target.value })} /></Field>
          <div className="info-box">Changing Python, ansible-core or Runner triggers an asynchronous rebuild. Running jobs block the change.</div>
          {error && <div className="form-error">{error}</div>}
        </div>
      )}
    </Modal>
  );
}

function PackagesPanel({ environment, onChanged, onInstall, onRemove }: { environment: Environment; onChanged: () => void; onInstall: () => void; onRemove: (pkg: Package) => void }) {
  const toast = useToast();
  const [outdated, setOutdated] = useState<OutdatedPackage[] | null>(null);
  const [loadingOutdated, setLoadingOutdated] = useState(false);
  const [busyPkg, setBusyPkg] = useState("");

  const check = async () => {
    setLoadingOutdated(true);
    try {
      const response = await api<{ items: OutdatedPackage[] }>(`/api/v1/environments/${environment.id}/packages/outdated`);
      setOutdated(response.items);
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setLoadingOutdated(false);
    }
  };

  const update = async (pkg: OutdatedPackage) => {
    setBusyPkg(pkg.name);
    try {
      await api(`/api/v1/environments/${environment.id}/packages`, { method: "POST", body: { packages: [`${pkg.name}==${pkg.latest_version}`] } });
      toast.push("success", `${pkg.name} updated.`);
      setOutdated((current) => current?.filter((item) => item.name !== pkg.name) || null);
      onChanged();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setBusyPkg("");
    }
  };

  return (
    <div className="detail-grid">
      <Card>
        <div className="card-heading"><div><h2>Installed Python packages</h2><p>A snapshot with an offline wheelhouse is created before every dependency change.</p></div><div className="row-actions"><Button size="sm" variant="ghost" icon={<RefreshCw size={14} />} loading={loadingOutdated} onClick={() => void check()}>Check updates</Button><Button size="sm" variant="primary" icon={<Upload size={14} />} onClick={onInstall}>Install package</Button></div></div>
        {environment.packages.length === 0 ? <EmptyState icon={<Boxes size={24} />} title="No packages recorded" description="Refresh or validate the environment." /> : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Package</th><th>Version</th><th>Latest</th><th /></tr></thead>
              <tbody>
                {environment.packages.map((pkg) => {
                  const updateAvailable = outdated?.find((item) => item.name.toLowerCase() === pkg.name.toLowerCase());
                  return (
                    <tr key={pkg.name}>
                      <td><strong>{pkg.name}</strong></td>
                      <td><code>{pkg.version}</code></td>
                      <td>{updateAvailable ? <span className="update-available">{updateAvailable.latest_version} <Button size="sm" variant="ghost" loading={busyPkg === pkg.name} onClick={() => void update(updateAvailable)}>Update</Button></span> : outdated ? <span className="subtle">current</span> : <span className="subtle">check</span>}</td>
                      <td><button className="icon-btn" title="Remove package" onClick={() => onRemove(pkg)}><Trash2 size={15} /></button></td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      <Card>
        <h2>Dependency safety</h2>
        <ul className="plain-list">
          <li>Every install, update or removal creates a numbered snapshot.</li>
          <li>Python snapshots include an offline wheelhouse for rollback.</li>
          <li>Galaxy snapshots archive roles and collections.</li>
          <li>Running jobs hold a shared environment lock, so packages cannot change underneath them.</li>
        </ul>
      </Card>
    </div>
  );
}

function InstallPackagesModal({ environment, onClose, onDone }: { environment: Environment; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [value, setValue] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <Modal open onClose={onClose} title={`Install Python packages into ${environment.name}`} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        const specs = value.split(/[\n,]+/).map((item) => item.trim()).filter(Boolean);
        await api(`/api/v1/environments/${environment.id}/packages`, { method: "POST", body: { packages: specs } });
        toast.push("success", "Packages installed.");
        onDone();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Install</Button></>}>
      <div className="form-grid">
        <Field label="Package requirements" required hint="One per line. Examples: ansible-lint==24.7.0, requests, pywinrm>=0.4">
          <textarea className="input mono" rows={6} value={value} onChange={(e) => setValue(e.target.value)} placeholder="ansible-lint==24.7.0&#10;requests" />
        </Field>
        <div className="info-box">pip is executed inside this environment's virtualenv only. An offline rollback snapshot is created first.</div>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function SnapshotsPanel({ snapshots, onRollback }: { snapshots: Snapshot[]; onRollback: (snapshot: Snapshot) => void }) {
  return (
    <Card>
      <div className="card-heading"><div><h2>Dependency snapshots</h2><p>Created automatically before installation, updates, removals and requirements imports.</p></div></div>
      {snapshots.length === 0 ? <EmptyState icon={<RotateCcw size={25} />} title="No snapshots yet" description="A snapshot is created with the first package or Galaxy change." /> : (
        <div className="table-wrap">
          <table className="table">
            <thead><tr><th>Created</th><th>Kind</th><th>Label</th><th>Contents</th><th /></tr></thead>
            <tbody>
              {snapshots.map((snapshot) => (
                <tr key={snapshot.id}>
                  <td>{formatDate(snapshot.created_at)}</td>
                  <td><span className="category-pill">{snapshot.kind}</span></td>
                  <td>{snapshot.label || "—"}</td>
                  <td><span className="subtle">{snapshot.freeze.length} Python packages · {snapshot.galaxy_roles.length} roles · {snapshot.galaxy_collections.length} collections</span></td>
                  <td><Button size="sm" variant="ghost" icon={<RotateCcw size={14} />} onClick={() => onRollback(snapshot)}>Roll back</Button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}

function UpdatesPanel({ environment, onReload }: { environment: Environment; onReload: () => void }) {
  const toast = useToast();
  const [data, setData] = useState<{ ansible?: { version: string; requires_python: string }; python_packages: OutdatedPackage[]; galaxy: { name: string; installed: string; latest: string; compatible: boolean }[] } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  const load = useCallback(async () => {
    setLoading(true);
    try {
      setData(await api(`/api/v1/environments/${environment.id}/updates`));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [environment.id]);

  useEffect(() => { void load(); }, [load]);

  if (loading) return <Loading label="Checking upstream versions…" />;
  if (error) return <ErrorBanner message={error} onRetry={() => void load()} />;
  return (
    <div className="detail-grid">
      <Card>
        <div className="card-heading"><div><h2>Runtime updates</h2><p>Detected, never installed automatically.</p></div><Button size="sm" variant="ghost" icon={<RefreshCw size={14} />} onClick={() => void load()}>Recheck</Button></div>
        <div className="update-block">
          <h3>ansible-core</h3>
          {data?.ansible ? (
            <div className="release-row"><div><strong>{environment.ansible_version} → {data.ansible.version}</strong><span>{data.ansible.requires_python || "compatible"}</span></div><Button size="sm" variant="secondary" onClick={() => toast.push("info", "Use Rebuild with the new ansible-core version from the environment editor.")}>How to update</Button></div>
          ) : <div className="side-empty">ansible-core is current.</div>}
        </div>
        <div className="update-block">
          <h3>Python packages <span className="count-badge">{data?.python_packages.length || 0}</span></h3>
          {data?.python_packages.length ? data.python_packages.map((pkg) => (
            <div className="release-row" key={pkg.name}><div><strong>{pkg.name} {pkg.version} → {pkg.latest_version}</strong><span>Manual update in the Python packages tab</span></div></div>
          )) : <div className="side-empty">No outdated Python packages.</div>}
        </div>
        <div className="update-block">
          <h3>Galaxy content <span className="count-badge">{data?.galaxy.length || 0}</span></h3>
          {data?.galaxy.length ? data.galaxy.map((item) => (
            <div className="release-row" key={item.name}><div><strong>{item.name} {item.installed} → {item.latest}</strong><span>{item.compatible ? "Compatible" : "Check Ansible version compatibility"}</span></div></div>
          )) : <div className="side-empty">Galaxy content is current.</div>}
        </div>
      </Card>
      <Card>
        <h2>Manual-only updates</h2>
        <p className="muted">No dependency update is ever applied automatically. Before each change the previous dependency state is archived for offline rollback.</p>
        <Button variant="secondary" onClick={onReload}>Reload environment</Button>
      </Card>
    </div>
  );
}
