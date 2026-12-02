import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ArrowRight, Check, Cpu, Download, Leaf, ShieldCheck, TerminalSquare } from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage } from "../api";
import type { AnsibleRelease, Environment, PythonRelease, PythonVersion, Task, User } from "../types";
import { Button, ErrorBanner, Field, Loading, useToast } from "../components/ui";
import { TaskProgress } from "../components/TaskProgress";

export function SetupPage() {
  const { acceptSession, setupStatus, refreshSetup } = useAuth();
  const navigate = useNavigate();
  const toast = useToast();
  const [step, setStep] = useState(1);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [confirm, setConfirm] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const [pythons, setPythons] = useState<PythonRelease[]>([]);
  const [pythonError, setPythonError] = useState("");
  const [loadingPython, setLoadingPython] = useState(false);
  const [installTask, setInstallTask] = useState<Task | null>(null);
  const [installed, setInstalled] = useState<PythonVersion[]>([]);
  const [selectedSeries, setSelectedSeries] = useState("");

  const [ansibleVersions, setAnsibleVersions] = useState<AnsibleRelease[]>([]);
  const [pythonID, setPythonID] = useState("");
  const [ansibleVersion, setAnsibleVersion] = useState("");
  const [environmentName, setEnvironmentName] = useState("Default");
  const [envTask, setEnvTask] = useState<Task | null>(null);
  const [envError, setEnvError] = useState("");

  const createAdmin = async () => {
    if (password !== confirm) {
      setError("Passwords do not match.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      const response = await api<{ user: User; csrf_token: string }>("/api/v1/setup", {
        method: "POST",
        body: { username, password }
      });
      acceptSession(response.user, response.csrf_token);
      setStep(2);
      void loadPythons();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  const loadPythons = async () => {
    setLoadingPython(true);
    setPythonError("");
    try {
      const response = await api<{ items: PythonRelease[] }>("/api/v1/python/available");
      setPythons(response.items);
      if (response.items[0]) setSelectedSeries(response.items[0].series);
      const installedResponse = await api<{ installed: PythonVersion[] }>("/api/v1/python");
      setInstalled(installedResponse.installed);
    } catch (e) {
      setPythonError(errorMessage(e));
    } finally {
      setLoadingPython(false);
    }
  };

  const loadAnsible = async () => {
    try {
      const [versions, pythonList] = await Promise.all([
        api<{ items: AnsibleRelease[] }>("/api/v1/ansible/available"),
        api<{ installed: PythonVersion[] }>("/api/v1/python")
      ]);
      setAnsibleVersions(versions.items);
      setInstalled(pythonList.installed);
      const ready = pythonList.installed.find((item) => item.status === "installed" || item.status === "partial");
      if (ready) setPythonID(ready.id);
      const latest = versions.items[0];
      if (latest) setAnsibleVersion(latest.version);
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  const installPython = async () => {
    const release = pythons.find((item) => item.series === selectedSeries);
    if (!release) return;
    setPythonError("");
    try {
      const response = await api<{ task: Task }>("/api/v1/python/install", {
        method: "POST",
        body: { series: release.series, version: release.version }
      });
      setInstallTask(response.task);
    } catch (e) {
      setPythonError(errorMessage(e));
    }
  };

  const createEnvironment = async () => {
    setEnvError("");
    try {
      const response = await api<{ task: Task }>("/api/v1/environments", {
        method: "POST",
        body: { name: environmentName, description: "Created during initial setup", python_version_id: pythonID, ansible_version: ansibleVersion, runner_version: "" }
      });
      setEnvTask(response.task);
    } catch (e) {
      setEnvError(errorMessage(e));
    }
  };

  const refreshInstalled = async () => {
    try {
      const response = await api<{ installed: PythonVersion[] }>("/api/v1/python");
      setInstalled(response.installed);
      const ready = response.installed.find((item) => item.status === "installed");
      if (ready) setPythonID(ready.id);
    } catch {
      // ignore
    }
  };

  const finish = () => {
    void refreshSetup();
    navigate("/", { replace: true });
  };

  const availableForSeries = useMemo(() => pythons.find((item) => item.series === selectedSeries), [pythons, selectedSeries]);
  const setupSkippedPython = installed.length === 0;

  return (
    <div className="setup-shell">
      <aside className="setup-aside">
        <div className="brand setup-brand">
          <div className="brand-mark">A</div>
          <div className="brand-copy"><strong>Ansible Manager</strong><span>Powerful underneath. Simple on the surface.</span></div>
        </div>
        <div className="setup-pitch">
          <h1>Your Ansible control plane, without the platform team.</h1>
          <p>Prepare runtimes once. Give operators a button. Keep every execution auditable.</p>
          <ul>
            <li><ShieldCheck size={18} /> Self-contained Python and Ansible runtimes</li>
            <li><TerminalSquare size={18} /> Live structured output over SSE</li>
            <li><Leaf size={18} /> Single binary, SQLite, no containers required</li>
          </ul>
        </div>
        <div className="setup-version">Version {setupStatus?.version || "unknown"}</div>
      </aside>
      <main className="setup-main">
        <div className="setup-progress">
          {["Administrator", "Python", "Environment", "Ready"].map((label, index) => (
            <div key={label} className={`setup-step ${step === index + 1 ? "active" : ""} ${step > index + 1 ? "done" : ""}`}>
              <span>{step > index + 1 ? <Check size={14} /> : index + 1}</span>
              {label}
            </div>
          ))}
        </div>
        {step === 1 && (
          <div className="setup-card">
            <h2>Create your administrator</h2>
            <p>This account has full access. There are no default credentials.</p>
            <Field label="Username" required hint="3–32 characters: letters, digits, dot, underscore, dash.">
              <input className="input" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
            </Field>
            <Field label="Password" required hint="At least 10 characters. Stored with Argon2id.">
              <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
            </Field>
            <Field label="Confirm password" required>
              <input className="input" type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" onKeyDown={(e) => e.key === "Enter" && void createAdmin()} />
            </Field>
            {error && <div className="form-error">{error}</div>}
            <Button variant="primary" onClick={() => void createAdmin()} loading={busy}>Create administrator <ArrowRight size={16} /></Button>
          </div>
        )}
        {step === 2 && (
          <div className="setup-card">
            <h2>Install a portable Python</h2>
            <p>Python is downloaded from python-build-standalone into the application data directory. The system Python is never modified.</p>
            {loadingPython ? <Loading label="Querying available Python versions…" /> : pythonError ? (
              <ErrorBanner message={pythonError} onRetry={() => void loadPythons()} />
            ) : (
              <>
                <div className="choice-grid">
                  {pythons.map((item) => (
                    <button key={item.series} className={`choice ${selectedSeries === item.series ? "selected" : ""}`} onClick={() => setSelectedSeries(item.series)}>
                      <Cpu size={20} />
                      <strong>Python {item.series}</strong>
                      <span>Patch {item.version} · {item.arch}</span>
                      {item.installed && <em>Installed</em>}
                    </button>
                  ))}
                </div>
                {availableForSeries && <p className="muted">Download size: {(availableForSeries.size / 1024 / 1024).toFixed(1)} MiB · SHA-256 verified</p>}
                {installTask ? (
                  <TaskProgress taskId={installTask.id} initial={installTask} onDone={(task) => { setInstallTask(null); if (task.status === "success") { toast.push("success", "Python installed."); void refreshInstalled(); } }} />
                ) : (
                  <div className="setup-actions">
                    <Button variant="primary" onClick={() => void installPython()} disabled={!availableForSeries} icon={<Download size={16} />}>Install Python {selectedSeries}</Button>
                    <Button variant="ghost" onClick={() => { setStep(3); void loadAnsible(); }}>Skip for now</Button>
                  </div>
                )}
                {installed.length > 0 && !installTask && (
                  <Button variant="secondary" onClick={() => { setStep(3); void loadAnsible(); }}>Continue with installed Python <ArrowRight size={16} /></Button>
                )}
              </>
            )}
          </div>
        )}
        {step === 3 && (
          <div className="setup-card">
            <h2>Create the first runtime environment</h2>
            <p>Ansible and Ansible Runner are installed into an isolated virtual environment.</p>
            {setupSkippedPython ? (
              <div className="info-box">No portable Python is installed yet. You can create the environment later under <strong>Environments</strong>.</div>
            ) : (
              <>
                <Field label="Environment name" required>
                  <input className="input" value={environmentName} onChange={(e) => setEnvironmentName(e.target.value)} />
                </Field>
                <Field label="Python interpreter" required>
                  <select className="input" value={pythonID} onChange={(e) => setPythonID(e.target.value)}>
                    {installed.filter((p) => p.status === "installed" || p.status === "partial").map((p) => <option key={p.id} value={p.id}>Python {p.version} ({p.series})</option>)}
                  </select>
                </Field>
                <Field label="ansible-core version" required>
                  <select className="input" value={ansibleVersion} onChange={(e) => setAnsibleVersion(e.target.value)}>
                    {ansibleVersions.map((v) => <option key={v.version} value={v.version}>{v.version}{v.requires_python ? ` · Python ${v.requires_python}` : ""}</option>)}
                  </select>
                </Field>
                {envTask ? (
                  <TaskProgress taskId={envTask.id} initial={envTask} onDone={(task) => { if (task.status === "success") { toast.push("success", "Runtime environment is ready."); setStep(4); } }} />
                ) : (
                  <div className="setup-actions">
                    <Button variant="primary" disabled={!pythonID || !ansibleVersion} onClick={() => void createEnvironment()}>Create environment <ArrowRight size={16} /></Button>
                    <Button variant="ghost" onClick={() => setStep(4)}>Skip</Button>
                  </div>
                )}
                {envError && <div className="form-error">{envError}</div>}
              </>
            )}
            {setupSkippedPython && <div className="setup-actions"><Button variant="primary" onClick={() => setStep(4)}>Continue <ArrowRight size={16} /></Button></div>}
          </div>
        )}
        {step === 4 && (
          <div className="setup-card setup-done">
            <div className="success-mark"><Check size={34} /></div>
            <h2>You're ready to automate.</h2>
            <p>Create an inventory, import a project and prepare a job template for your operators.</p>
            <div className="setup-summary">
              <div><span>Administrator</span><strong>{username}</strong></div>
              <div><span>Python</span><strong>{installed[0] ? installed[0].version : "Install later"}</strong></div>
              <div><span>Environment</span><strong>{environmentName || "—"}</strong></div>
            </div>
            <Button variant="primary" onClick={finish}>Open Ansible Manager <ArrowRight size={16} /></Button>
          </div>
        )}
      </main>
    </div>
  );
}
