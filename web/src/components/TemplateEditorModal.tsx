import { useEffect, useMemo, useState } from "react";
import { Plus, Trash2 } from "lucide-react";
import { api, errorMessage } from "../api";
import type { Credential, Environment, Inventory, JobTemplate, Page, Playbook, Project, TemplateParam } from "../types";
import { Button, Field, Loading, Modal, Toggle, useToast } from "./ui";

const emptyParam = (): TemplateParam => ({
  key: "",
  label: "",
  type: "text",
  required: false,
  operator_editable: true,
  default: "",
  description: "",
  extra_var: ""
});

export function TemplateEditorModal({ template, onClose, onSaved }: { template?: JobTemplate; onClose: () => void; onSaved: (template: JobTemplate) => void }) {
  const toast = useToast();
  const [projects, setProjects] = useState<Project[]>([]);
  const [playbooks, setPlaybooks] = useState<Playbook[]>([]);
  const [inventories, setInventories] = useState<Inventory[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [form, setForm] = useState({
    name: template?.name || "",
    description: template?.description || "",
    category: template?.category || "General",
    project_id: template?.project_id || "",
    playbook_id: template?.playbook_id || "",
    inventory_id: template?.inventory_id || "",
    environment_id: template?.environment_id || "",
    credential_ids: template?.credential_ids || ([] as string[]),
    target_hosts: template?.target_hosts || "all",
    target_groups: (template?.target_groups || []).join(", "),
    allow_inventory_override: template?.allow_inventory_override ?? false,
    allow_target_override: template?.allow_target_override ?? true,
    allow_check_mode: template?.allow_check_mode ?? true,
    allow_diff_mode: template?.allow_diff_mode ?? true,
    allow_verbosity: template?.allow_verbosity ?? true,
    allow_environment_override: template?.allow_environment_override ?? false,
    default_verbosity: template?.default_verbosity ?? 0,
    timeout_seconds: template?.timeout_seconds ?? 3600,
    instructions: template?.instructions || ""
  });
  const [params, setParams] = useState<TemplateParam[]>(template?.params || []);

  useEffect(() => {
    Promise.all([
      api<Page<Project>>("/api/v1/projects?page_size=200"),
      api<Page<Inventory>>("/api/v1/inventories?page_size=200"),
      api<{ items: Environment[] }>("/api/v1/environments"),
      api<Page<Credential>>("/api/v1/credentials")
    ]).then(([projectData, inventoryData, envData, credentialData]) => {
      setProjects(projectData.items);
      setInventories(inventoryData.items);
      setEnvironments(envData.items);
      setCredentials(credentialData.items);
      if (!template && projectData.items[0]) setForm((current) => ({ ...current, project_id: projectData.items[0].id }));
      if (!template && credentialData.items.length === 0) setCredentials([]);
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoading(false));
  }, [template]);

  useEffect(() => {
    if (!form.project_id) { setPlaybooks([]); return; }
    api<{ items: Playbook[] }>(`/api/v1/projects/${form.project_id}/playbooks`)
      .then((response) => {
        setPlaybooks(response.items);
        if (form.playbook_id && !response.items.some((item) => item.id === form.playbook_id)) {
          setForm((current) => ({ ...current, playbook_id: "" }));
        }
      })
      .catch((e) => setError(errorMessage(e)));
  }, [form.project_id]); // eslint-disable-line react-hooks/exhaustive-deps

  const selectedPlaybook = useMemo(() => playbooks.find((item) => item.id === form.playbook_id), [playbooks, form.playbook_id]);

  useEffect(() => {
    if (!selectedPlaybook) return;
    setForm((current) => ({
      ...current,
      inventory_id: current.inventory_id || selectedPlaybook.default_inventory_id || "",
      environment_id: current.environment_id || selectedPlaybook.default_environment_id || "",
      category: current.category === "General" && selectedPlaybook.category ? selectedPlaybook.category : current.category,
      name: current.name || selectedPlaybook.name
    }));
  }, [selectedPlaybook]);

  const updateParam = (index: number, patch: Partial<TemplateParam>) => {
    setParams((current) => current.map((param, i) => i === index ? { ...param, ...patch } : param));
  };

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const cleanedParams = params.map((param) => {
        let def: unknown = param.default;
        if (param.type === "number" && def !== "" && def !== undefined && def !== null) def = Number(def);
        if (param.type === "checkbox") {
          def = def === true || def === "true";
          if (!param.required && def === false) def = false;
        }
        if (param.type === "text" || param.type === "textarea" || param.type === "select") {
          if (def === "") def = null;
        }
        return {
          ...param,
          options: param.type === "select" ? (param.options || []).filter(Boolean) : undefined,
          default: def
        };
      });
      const body = {
        ...form,
        target_groups: form.target_groups.split(",").map((value) => value.trim()).filter(Boolean),
        params: cleanedParams
      };
      const saved = template
        ? await api<JobTemplate>(`/api/v1/job-templates/${template.id}`, { method: "PATCH", body })
        : await api<JobTemplate>("/api/v1/job-templates", { method: "POST", body });
      toast.push("success", template ? "Job template updated." : "Job template created.");
      onSaved(saved);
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
      title={template ? `Edit ${template.name}` : "New job template"}
      wide
      footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>{template ? "Save changes" : "Create template"}</Button></>}
    >
      {loading ? <Loading /> : (
        <div className="form-grid">
          <div className="form-grid two">
            <Field label="Name" required><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
            <Field label="Category"><input className="input" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })} placeholder="General" /></Field>
          </div>
          <Field label="Description"><textarea className="input" rows={2} value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></Field>
          <div className="form-grid two">
            <Field label="Project" required>
              <select className="input" value={form.project_id} onChange={(e) => setForm({ ...form, project_id: e.target.value, playbook_id: "" })}>
                <option value="">Choose project…</option>
                {projects.map((project) => <option key={project.id} value={project.id}>{project.name}</option>)}
              </select>
            </Field>
            <Field label="Playbook entrypoint" required>
              <select className="input" value={form.playbook_id} onChange={(e) => setForm({ ...form, playbook_id: e.target.value })} disabled={!form.project_id}>
                <option value="">Choose playbook…</option>
                {playbooks.map((playbook) => <option key={playbook.id} value={playbook.id}>{playbook.name} — {playbook.entrypoint}</option>)}
              </select>
            </Field>
            <Field label="Default inventory">
              <select className="input" value={form.inventory_id} onChange={(e) => setForm({ ...form, inventory_id: e.target.value })}>
                <option value="">No default</option>
                {inventories.map((inventory) => <option key={inventory.id} value={inventory.id}>{inventory.name}</option>)}
              </select>
            </Field>
            <Field label="Default runtime environment">
              <select className="input" value={form.environment_id} onChange={(e) => setForm({ ...form, environment_id: e.target.value })}>
                <option value="">No default</option>
                {environments.filter((environment) => environment.status === "ready").map((environment) => <option key={environment.id} value={environment.id}>{environment.name} · Ansible {environment.ansible_version}</option>)}
              </select>
            </Field>
          </div>
          <Field label="Default target pattern" hint="Examples: all, webservers, web01,web02, group:&other">
            <input className="input" value={form.target_hosts} onChange={(e) => setForm({ ...form, target_hosts: e.target.value })} />
          </Field>
          <Field label="Default target groups" hint="Comma separated group names. These replace the target pattern when set.">
            <input className="input" value={form.target_groups} onChange={(e) => setForm({ ...form, target_groups: e.target.value })} />
          </Field>
          <Field label="Assigned credentials" hint="Credentials are encrypted and never returned by the API.">
            <div className="credential-choice-list">
              {credentials.length === 0 && <span className="muted small">No credentials available.</span>}
              {credentials.map((credential) => (
                <label key={credential.id} className="checkbox-row">
                  <input
                    type="checkbox"
                    checked={form.credential_ids.includes(credential.id)}
                    onChange={(event) => setForm({
                      ...form,
                      credential_ids: event.target.checked
                        ? [...form.credential_ids, credential.id]
                        : form.credential_ids.filter((id) => id !== credential.id)
                    })}
                  />
                  <span>{credential.name} <small className="muted">{credential.type_name}</small></span>
                </label>
              ))}
            </div>
          </Field>
          <Field label="Operator instructions" hint="Shown before the job is started.">
            <textarea className="input" rows={3} value={form.instructions} onChange={(e) => setForm({ ...form, instructions: e.target.value })} />
          </Field>
          <div className="permission-grid">
            <Toggle checked={form.allow_check_mode} onChange={(v) => setForm({ ...form, allow_check_mode: v })} label="Allow check mode" />
            <Toggle checked={form.allow_diff_mode} onChange={(v) => setForm({ ...form, allow_diff_mode: v })} label="Allow diff mode" />
            <Toggle checked={form.allow_verbosity} onChange={(v) => setForm({ ...form, allow_verbosity: v })} label="Allow verbosity override" />
            <Toggle checked={form.allow_inventory_override} onChange={(v) => setForm({ ...form, allow_inventory_override: v })} label="Allow inventory override" />
            <Toggle checked={form.allow_environment_override} onChange={(v) => setForm({ ...form, allow_environment_override: v })} label="Allow runtime override" />
            <Toggle checked={form.allow_target_override} onChange={(v) => setForm({ ...form, allow_target_override: v })} label="Allow target override" />
          </div>
          <div className="form-grid two">
            <Field label="Default verbosity">
              <select className="input" value={form.default_verbosity} onChange={(e) => setForm({ ...form, default_verbosity: Number(e.target.value) })}>
                {[0, 1, 2, 3, 4, 5].map((v) => <option key={v} value={v}>-{v === 0 ? "normal" : "v".repeat(v)}</option>)}
              </select>
            </Field>
            <Field label="Timeout (seconds)">
              <input className="input" type="number" min={10} max={86400} value={form.timeout_seconds} onChange={(e) => setForm({ ...form, timeout_seconds: Number(e.target.value) })} />
            </Field>
          </div>

          <div className="form-section-heading">
            <div><h3>Operator parameters</h3><p>Each parameter becomes an Ansible extra variable.</p></div>
            <Button size="sm" variant="secondary" icon={<Plus size={14} />} onClick={() => setParams((current) => [...current, emptyParam()])}>Add parameter</Button>
          </div>
          {params.length === 0 && <div className="empty-inline">No parameters. The operator just presses Run.</div>}
          {params.map((param, index) => (
            <div className="param-editor" key={index}>
              <div className="form-grid three">
                <Field label="Variable key" required><input className="input" value={param.key} onChange={(e) => updateParam(index, { key: e.target.value })} placeholder="backup_retention" /></Field>
                <Field label="Label" required><input className="input" value={param.label} onChange={(e) => updateParam(index, { label: e.target.value })} placeholder="Retention days" /></Field>
                <Field label="Type">
                  <select className="input" value={param.type} onChange={(e) => updateParam(index, { type: e.target.value as TemplateParam["type"] })}>
                    {["text", "textarea", "number", "checkbox", "select"].map((type) => <option key={type} value={type}>{type}</option>)}
                  </select>
                </Field>
              </div>
              <Field label="Description"><input className="input" value={param.description || ""} onChange={(e) => updateParam(index, { description: e.target.value })} /></Field>
              {param.type === "select" && (
                <Field label="Options (comma separated)"><input className="input" value={(param.options || []).join(", ")} onChange={(e) => updateParam(index, { options: e.target.value.split(",").map((value) => value.trim()).filter(Boolean) })} /></Field>
              )}
              <div className="form-grid three">
                <Field label="Default value">
                  {param.type === "checkbox" ? (
                    <label className="checkbox-row"><input type="checkbox" checked={Boolean(param.default)} onChange={(e) => updateParam(index, { default: e.target.checked })} /><span>Default checked</span></label>
                  ) : (
                    <input className="input" type={param.type === "number" ? "number" : "text"} value={String(param.default ?? "")} onChange={(e) => updateParam(index, { default: e.target.value })} />
                  )}
                </Field>
                <Field label="Extra variable name" hint="Optional. Defaults to the key."><input className="input" value={param.extra_var || ""} onChange={(e) => updateParam(index, { extra_var: e.target.value })} /></Field>
                <div className="param-flags">
                  <label className="checkbox-row"><input type="checkbox" checked={param.required} onChange={(e) => updateParam(index, { required: e.target.checked })} /><span>Required</span></label>
                  <label className="checkbox-row"><input type="checkbox" checked={param.operator_editable} onChange={(e) => updateParam(index, { operator_editable: e.target.checked })} /><span>Operator editable</span></label>
                </div>
              </div>
              <Button size="sm" variant="ghost" icon={<Trash2 size={14} />} onClick={() => setParams((current) => current.filter((_, i) => i !== index))}>Remove</Button>
            </div>
          ))}
          {error && <div className="form-error">{error}</div>}
        </div>
      )}
    </Modal>
  );
}
