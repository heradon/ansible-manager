import { useEffect, useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { ChevronDown, Play, Rocket, Server, SlidersHorizontal } from "lucide-react";
import { api, errorMessage } from "../api";
import type { Job, JobTemplate } from "../types";
import { Button, Field, Modal, Spinner, useToast } from "./ui";

interface RunOptions {
  inventories: { id: string; name: string; description: string }[];
  environments: { id: string; name: string; status: string; ansible_version: string }[];
}

interface Targets {
  groups: { name: string; parent?: string; host_count: number }[];
  hosts: { name: string; groups: string[] }[];
}

export function RunTemplateModal({ template, onClose }: { template: JobTemplate; onClose: () => void }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [values, setValues] = useState<Record<string, unknown>>(() => {
    const initial: Record<string, unknown> = {};
    for (const param of template.params) {
      if (param.default !== undefined && param.default !== null) initial[param.key] = param.default;
      else if (param.type === "checkbox") initial[param.key] = false;
    }
    return initial;
  });
  const [advanced, setAdvanced] = useState(false);
  const [inventoryID, setInventoryID] = useState("");
  const [environmentID, setEnvironmentID] = useState("");
  const [targetHosts, setTargetHosts] = useState("");
  const [targetGroups, setTargetGroups] = useState<string[]>([]);
  const [check, setCheck] = useState(false);
  const [diff, setDiff] = useState(false);
  const [verbosity, setVerbosity] = useState(template.default_verbosity);
  const [options, setOptions] = useState<RunOptions | null>(null);
  const [targets, setTargets] = useState<Targets | null>(null);
  const [loadingTargets, setLoadingTargets] = useState(false);
  const [customTarget, setCustomTarget] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!advanced) return;
    void api<RunOptions>("/api/v1/run-options").then(setOptions).catch(() => setOptions({ inventories: [], environments: [] }));
  }, [advanced]);

  const chosenInventory = inventoryID || template.inventory_id || "";
  useEffect(() => {
    if (!advanced || !customTarget || !chosenInventory) {
      setTargets(null);
      return;
    }
    setLoadingTargets(true);
    api<Targets>(`/api/v1/run-options/targets?inventory_id=${encodeURIComponent(chosenInventory)}&template_id=${encodeURIComponent(template.id)}`)
      .then(setTargets)
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setLoadingTargets(false));
  }, [advanced, customTarget, chosenInventory, template.id]);

  const missingRequired = useMemo(
    () => template.params.filter((param) => param.required && (values[param.key] === undefined || values[param.key] === "")),
    [template.params, values]
  );

  const submit = async () => {
    if (missingRequired.length > 0) {
      setError(`Please fill in: ${missingRequired.map((p) => p.label).join(", ")}`);
      return;
    }
    setBusy(true);
    setError("");
    try {
      const body: Record<string, unknown> = { params: values, check, diff, verbosity };
      if (advanced && inventoryID && inventoryID !== template.inventory_id) body.inventory_id = inventoryID;
      if (advanced && environmentID && environmentID !== template.environment_id) body.environment_id = environmentID;
      if (advanced && (targetGroups.length > 0 || targetHosts)) {
        body.target_groups = targetGroups;
        body.target_hosts = targetHosts;
      }
      const job = await api<Job>(`/api/v1/job-templates/${template.id}/run`, { method: "POST", body });
      toast.push("success", "Job queued. Live output is ready.");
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
      title={`Run ${template.name}`}
      wide
      footer={
        <>
          <Button variant="ghost" onClick={onClose}>Cancel</Button>
          <Button variant="primary" icon={<Rocket size={16} />} loading={busy} onClick={() => void submit()}>
            Start job
          </Button>
        </>
      }
    >
      <div className="run-summary">
        <div><span>Playbook</span><strong>{template.playbook_entrypoint}</strong></div>
        <div><span>Inventory</span><strong>{template.inventory_name || "—"}</strong></div>
        <div><span>Runtime</span><strong>{template.environment_name || "—"}</strong></div>
      </div>
      {template.instructions && <div className="instruction-box">{template.instructions}</div>}
      {template.params.length > 0 ? (
        <div className="form-grid run-params">
          {template.params.map((param) => (
            <Field key={param.key} label={param.label} required={param.required} hint={param.description || (param.operator_editable ? undefined : "Fixed by the administrator")}>
              {param.type === "textarea" ? (
                <textarea
                  className="input"
                  rows={4}
                  value={String(values[param.key] ?? "")}
                  disabled={!param.operator_editable}
                  onChange={(event) => setValues((current) => ({ ...current, [param.key]: event.target.value }))}
                />
              ) : param.type === "checkbox" ? (
                <label className="checkbox-row">
                  <input
                    type="checkbox"
                    checked={Boolean(values[param.key])}
                    disabled={!param.operator_editable}
                    onChange={(event) => setValues((current) => ({ ...current, [param.key]: event.target.checked }))}
                  />
                  <span>{param.description || "Enabled"}</span>
                </label>
              ) : param.type === "select" ? (
                <select
                  className="input"
                  value={String(values[param.key] ?? "")}
                  disabled={!param.operator_editable}
                  onChange={(event) => setValues((current) => ({ ...current, [param.key]: event.target.value }))}
                >
                  <option value="">Choose…</option>
                  {param.options?.map((option) => <option key={option} value={option}>{option}</option>)}
                </select>
              ) : (
                <input
                  className="input"
                  type={param.type === "number" ? "number" : "text"}
                  value={String(values[param.key] ?? "")}
                  disabled={!param.operator_editable}
                  onChange={(event) => setValues((current) => ({ ...current, [param.key]: param.type === "number" ? Number(event.target.value) : event.target.value }))}
                />
              )}
            </Field>
          ))}
        </div>
      ) : (
        <p className="muted">This template needs no parameters. Start it with one click.</p>
      )}
      <button className={`advanced-toggle ${advanced ? "open" : ""}`} onClick={() => setAdvanced((value) => !value)}>
        <SlidersHorizontal size={16} /> Advanced options <ChevronDown size={15} />
      </button>
      {advanced && (
        <div className="advanced-panel">
          <div className="form-grid two">
            {template.allow_inventory_override && (
              <Field label="Inventory override" hint="Use the prepared default unless you need a different inventory.">
                <select className="input" value={inventoryID} onChange={(event) => setInventoryID(event.target.value)}>
                  <option value="">Default: {template.inventory_name || "none"}</option>
                  {options?.inventories.map((inventory) => <option key={inventory.id} value={inventory.id}>{inventory.name}</option>)}
                </select>
              </Field>
            )}
            {template.allow_environment_override && (
              <Field label="Runtime environment override">
                <select className="input" value={environmentID} onChange={(event) => setEnvironmentID(event.target.value)}>
                  <option value="">Default: {template.environment_name || "none"}</option>
                  {options?.environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name} · Ansible {environment.ansible_version}</option>)}
                </select>
              </Field>
            )}
            {template.allow_verbosity && (
              <Field label="Verbosity">
                <select className="input" value={verbosity} onChange={(event) => setVerbosity(Number(event.target.value))}>
                  {[0, 1, 2, 3, 4, 5].map((v) => <option key={v} value={v}>-{v === 0 ? "normal" : "v".repeat(v)}</option>)}
                </select>
              </Field>
            )}
          </div>
          <div className="check-row">
            {template.allow_check_mode && <label className="checkbox-row"><input type="checkbox" checked={check} onChange={(event) => setCheck(event.target.checked)} /><span>Check mode (preview changes)</span></label>}
            {template.allow_diff_mode && <label className="checkbox-row"><input type="checkbox" checked={diff} onChange={(event) => setDiff(event.target.checked)} /><span>Diff mode</span></label>}
          </div>
          {template.allow_target_override && (
            <div className="target-override">
              <label className="checkbox-row"><input type="checkbox" checked={customTarget} onChange={(event) => setCustomTarget(event.target.checked)} /><span>Override target hosts</span></label>
              {customTarget && (
                <div className="target-picker">
                  <div className="muted small">Default: <code>{template.target_hosts || "all"}</code>{template.target_groups.length > 0 ? ` + groups ${template.target_groups.join(", ")}` : ""}</div>
                  <div className="target-all">
                    <Button size="sm" variant={targetHosts === "all" && targetGroups.length === 0 ? "primary" : "secondary"} onClick={() => { setTargetHosts("all"); setTargetGroups([]); }}><Server size={14} /> All hosts</Button>
                    <Button size="sm" variant={targetHosts === "" && targetGroups.length === 0 ? "primary" : "secondary"} onClick={() => { setTargetHosts(""); setTargetGroups([]); }}>Use default</Button>
                  </div>
                  {loadingTargets ? <Spinner /> : targets && (
                    <div className="target-columns">
                      <div>
                        <h4>Groups</h4>
                        {targets.groups.length === 0 && <div className="muted small">No groups.</div>}
                        {targets.groups.map((group) => (
                          <label key={group.name} className="checkbox-row">
                            <input
                              type="checkbox"
                              checked={targetGroups.includes(group.name)}
                              onChange={(event) => {
                                setTargetHosts("");
                                setTargetGroups((current) => event.target.checked ? [...current, group.name] : current.filter((name) => name !== group.name));
                              }}
                            />
                            <span>{group.name} <small className="muted">({group.host_count} direct hosts)</small></span>
                          </label>
                        ))}
                      </div>
                      <div>
                        <h4>Hosts</h4>
                        <div className="host-check-list">
                          {targets.hosts.map((host) => (
                            <label key={host.name} className="checkbox-row">
                              <input
                                type="checkbox"
                                checked={targetHosts.split(",").map((h) => h.trim()).includes(host.name)}
                                onChange={(event) => {
                                  const set = new Set(targetHosts && targetHosts !== "all" ? targetHosts.split(",").map((h) => h.trim()).filter(Boolean) : []);
                                  if (event.target.checked) set.add(host.name); else set.delete(host.name);
                                  setTargetGroups([]);
                                  setTargetHosts([...set].join(","));
                                }}
                              />
                              <span>{host.name}</span>
                            </label>
                          ))}
                        </div>
                      </div>
                    </div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      )}
      {error && <div className="form-error">{error}</div>}
      <div className="run-footnote"><Play size={14} /> The job is queued immediately and continues even if you close this window.</div>
    </Modal>
  );
}
