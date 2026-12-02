import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { Play } from "lucide-react";
import { api, errorMessage } from "../api";
import type { Credential, Environment, Inventory, Job, Page, Playbook, Project } from "../types";
import { Button, Field, Loading, Modal, useToast } from "./ui";
import { CodeEditor } from "./CodeEditor";

export function DirectRunModal({ onClose }: { onClose: () => void }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [projects, setProjects] = useState<Project[]>([]);
  const [playbooks, setPlaybooks] = useState<Playbook[]>([]);
  const [inventories, setInventories] = useState<Inventory[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [loading, setLoading] = useState(true);
  const [projectID, setProjectID] = useState("");
  const [playbookID, setPlaybookID] = useState("");
  const [inventoryID, setInventoryID] = useState("");
  const [environmentID, setEnvironmentID] = useState("");
  const [targetPattern, setTargetPattern] = useState("all");
  const [credentialIDs, setCredentialIDs] = useState<string[]>([]);
  const [extraVars, setExtraVars] = useState("{}");
  const [check, setCheck] = useState(false);
  const [diff, setDiff] = useState(false);
  const [verbosity, setVerbosity] = useState(0);
  const [timeout, setTimeoutValue] = useState(3600);
  const [priority, setPriority] = useState(0);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    Promise.all([
      api<Page<Project>>("/api/v1/projects?page_size=200"),
      api<Page<Inventory>>("/api/v1/inventories?page_size=200"),
      api<{ items: Environment[] }>("/api/v1/environments"),
      api<Page<Credential>>("/api/v1/credentials")
    ]).then(([projectData, inventoryData, envData, credentialData]) => {
      setProjects(projectData.items);
      setInventories(inventoryData.items);
      setEnvironments(envData.items.filter((environment) => environment.status === "ready"));
      setCredentials(credentialData.items);
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoading(false));
  }, []);

  useEffect(() => {
    setPlaybookID("");
    if (!projectID) { setPlaybooks([]); return; }
    api<{ items: Playbook[] }>(`/api/v1/projects/${projectID}/playbooks`)
      .then((response) => setPlaybooks(response.items))
      .catch((e) => setError(errorMessage(e)));
  }, [projectID]);

  const playbook = useMemo(() => playbooks.find((item) => item.id === playbookID), [playbooks, playbookID]);

  const submit = async () => {
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(extraVars || "{}");
      if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") throw new Error("Extra variables must be a JSON object.");
    } catch (e) {
      setError(`Invalid extra variables: ${errorMessage(e)}`);
      return;
    }
    setBusy(true);
    setError("");
    try {
      const job = await api<Job>("/api/v1/jobs", {
        method: "POST",
        body: {
          name,
          project_id: projectID,
          playbook_id: playbookID,
          inventory_id: inventoryID,
          environment_id: environmentID,
          target_hosts: targetPattern,
          extra_vars: parsed,
          credential_ids: credentialIDs,
          check,
          diff,
          verbosity,
          timeout_seconds: timeout,
          priority
        }
      });
      toast.push("success", "Direct execution queued.");
      onClose();
      navigate(`/jobs/${job.id}`);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title="Direct playbook execution"
      wide
      footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" icon={<Play size={15} />} loading={busy} onClick={() => void submit()}>Run playbook</Button></>}
    >
      {loading ? <Loading /> : (
        <div className="form-grid">
          <div className="form-grid two">
            <Field label="Project" required>
              <select className="input" value={projectID} onChange={(e) => setProjectID(e.target.value)}>
                <option value="">Choose a project…</option>
                {projects.map((project) => <option key={project.id} value={project.id}>{project.name}</option>)}
              </select>
            </Field>
            <Field label="Playbook" required>
              <select className="input" value={playbookID} onChange={(e) => setPlaybookID(e.target.value)} disabled={!projectID}>
                <option value="">Choose a registered playbook…</option>
                {playbooks.map((item) => <option key={item.id} value={item.id}>{item.name} — {item.entrypoint}</option>)}
              </select>
            </Field>
            <Field label="Inventory" required>
              <select className="input" value={inventoryID} onChange={(e) => setInventoryID(e.target.value)}>
                <option value="">Choose an inventory…</option>
                {inventories.map((inventory) => <option key={inventory.id} value={inventory.id}>{inventory.name} ({inventory.host_count} hosts)</option>)}
              </select>
            </Field>
            <Field label="Runtime environment" required>
              <select className="input" value={environmentID} onChange={(e) => setEnvironmentID(e.target.value)}>
                <option value="">Choose an environment…</option>
                {environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name} · Ansible {environment.ansible_version}</option>)}
              </select>
            </Field>
          </div>
          <Field label="Target pattern" required hint="Ansible pattern: all, group, host, comma lists, & intersections, ! exclusions.">
            <input className="input" value={targetPattern} onChange={(e) => setTargetPattern(e.target.value)} />
          </Field>
          <Field label="Job name" hint="Defaults to the playbook name.">
            <input className="input" value={name} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Extra variables (JSON object)">
            <CodeEditor value={extraVars} onChange={setExtraVars} height="180px" />
          </Field>
          <Field label="Credentials">
            <div className="credential-choice-list">
              {credentials.length === 0 && <span className="muted small">No credentials defined.</span>}
              {credentials.map((credential) => (
                <label key={credential.id} className="checkbox-row">
                  <input
                    type="checkbox"
                    checked={credentialIDs.includes(credential.id)}
                    onChange={(e) => setCredentialIDs((current) => e.target.checked ? [...current, credential.id] : current.filter((id) => id !== credential.id))}
                  />
                  <span>{credential.name} <small className="muted">{credential.type_name}</small></span>
                </label>
              ))}
            </div>
          </Field>
          <div className="form-grid three">
            <Field label="Verbosity">
              <select className="input" value={verbosity} onChange={(e) => setVerbosity(Number(e.target.value))}>
                {[0, 1, 2, 3, 4, 5].map((v) => <option key={v} value={v}>-{v === 0 ? "normal" : "v".repeat(v)}</option>)}
              </select>
            </Field>
            <Field label="Timeout (seconds)">
              <input className="input" type="number" min={10} max={86400} value={timeout} onChange={(e) => setTimeoutValue(Number(e.target.value))} />
            </Field>
            <Field label="Priority" hint="Higher values run first.">
              <input className="input" type="number" min={-100} max={100} value={priority} onChange={(e) => setPriority(Number(e.target.value))} />
            </Field>
            <div className="check-row self-end">
              <label className="checkbox-row"><input type="checkbox" checked={check} onChange={(e) => setCheck(e.target.checked)} /><span>Check mode</span></label>
              <label className="checkbox-row"><input type="checkbox" checked={diff} onChange={(e) => setDiff(e.target.checked)} /><span>Diff mode</span></label>
            </div>
          </div>
          {playbook && <div className="info-box">Entrypoint: <code>{playbook.entrypoint}</code></div>}
          {error && <div className="form-error">{error}</div>}
        </div>
      )}
    </Modal>
  );
}

