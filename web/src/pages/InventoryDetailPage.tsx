import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import {
  AlertTriangle,
  ArrowLeft,
  ChevronDown,
  ChevronRight,
  Database,
  Download,
  Fingerprint,
  FolderPlus,
  KeyRound,
  Pencil,
  Plus,
  RefreshCw,
  Save,
  Server,
  ShieldCheck,
  Trash2,
  Users,
  Wifi
} from "lucide-react";
import { api, APIError, downloadFile, errorMessage } from "../api";
import type { Credential, Environment, Inventory, InventoryCredentialAssignment, InventoryGroupModel, InventoryModel, ParsedInventory } from "../types";
import {
  Button,
  Card,
  ConfirmDialog,
  EmptyState,
  ErrorBanner,
  Field,
  formatDate,
  IconButton,
  Loading,
  Modal,
  PageHeader,
  StatusBadge,
  useToast
} from "../components/ui";
import { CodeEditor } from "../components/CodeEditor";

interface InventoryResponse {
  inventory: Inventory;
  content: string;
  parsed: ParsedInventory;
  model: InventoryModel;
  credentials: InventoryCredentialAssignment[];
}

interface HostKeyResult {
  host: string;
  address?: string;
  port?: number;
  ok: boolean;
  skipped?: boolean;
  keys?: number;
  fingerprints?: string[];
  error?: string;
}

interface HostKeyResponse {
  known_hosts: string;
  results: HostKeyResult[];
  trusted: number;
  failed: number;
  skipped: number;
}

type EditState =
  | { kind: "group-vars"; path: string[]; name: string; value: string }
  | { kind: "host-vars"; path: string[]; host: string; value: string }
  | { kind: "add-host"; path: string[]; group: string }
  | { kind: "add-group"; path: string[]; parent: string }
  | { kind: "rename-group"; path: string[]; name: string }
  | null;

export function InventoryDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const toast = useToast();
  const [data, setData] = useState<InventoryResponse | null>(null);
  const [model, setModel] = useState<InventoryModel | null>(null);
  const [yaml, setYaml] = useState("");
  const [contentDirty, setContentDirty] = useState(false);
  const [tab, setTab] = useState<"visual" | "yaml" | "credentials">("visual");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [conflict, setConflict] = useState(false);
  const [edit, setEdit] = useState<EditState>(null);
  const [propertiesOpen, setPropertiesOpen] = useState(false);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [validateOpen, setValidateOpen] = useState(false);
  const [testOpen, setTestOpen] = useState(false);
  const [trustOpen, setTrustOpen] = useState<string[] | null>(null);
  const [deleteGroup, setDeleteGroup] = useState<{ path: string[]; name: string } | null>(null);
  const [deleteHost, setDeleteHost] = useState<{ path: string[]; host: string } | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api<InventoryResponse>(`/api/v1/inventories/${id}`);
      setData(response);
      const normalized = normalizeModel(response.model);
      setModel(normalized);
      setYaml(response.content);
      setName(response.inventory.name);
      setDescription(response.inventory.description);
      setContentDirty(false);
      setConflict(false);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (contentDirty) {
        event.preventDefault();
        event.returnValue = "";
      }
    };
    window.addEventListener("beforeunload", beforeUnload);
    return () => window.removeEventListener("beforeunload", beforeUnload);
  }, [contentDirty]);

  const switchTab = (next: typeof tab) => {
    if (next === tab) return;
    if (contentDirty && !window.confirm("Discard unsaved inventory edits?")) return;
    if (contentDirty) {
      void load();
    }
    setTab(next);
  };

  const save = async () => {
    if (!data || !model) return;
    setSaving(true);
    setError("");
    try {
      const body: Record<string, unknown> = {
        name,
        description,
        expected_version: data.inventory.version
      };
      if (tab === "yaml") body.content = yaml;
      else body.model = model;
      await api(`/api/v1/inventories/${id}`, { method: "PUT", body });
      toast.push("success", "Inventory saved.");
      setContentDirty(false);
      await load();
    } catch (e) {
      if (e instanceof APIError && e.code === "version_conflict") {
        setConflict(true);
        setError("Another user changed this inventory. Your draft was kept. Reload to merge manually.");
      } else {
        setError(errorMessage(e));
      }
    } finally {
      setSaving(false);
    }
  };

  const editGroupVars = (path: string[], group: InventoryGroupModel, groupName: string) => {
    setEdit({ kind: "group-vars", path, name: groupName, value: JSON.stringify(group.vars || {}, null, 2) });
  };

  const groupAt = (root: InventoryModel, path: string[]): InventoryGroupModel | null => {
    let group: InventoryGroupModel | undefined = root.all;
    for (const name of path) {
      group = group?.children?.[name];
      if (!group) return null;
    }
    return group || null;
  };

  const updateAtPath = (root: InventoryModel, path: string[], updater: (group: InventoryGroupModel) => void): InventoryModel => {
    const next: InventoryModel = structuredClone(root);
    const group = groupAt(next, path);
    if (!group) return next;
    updater(group);
    return next;
  };

  if (loading) return <Loading label="Loading inventory…" />;
  if (error && !data) return <ErrorBanner message={error} onRetry={() => void load()} />;
  if (!data || !model) return null;

  const hostCount = data.parsed.host_order.length;
  const groupCount = Object.keys(data.parsed.groups).length - 1;

  return (
    <div className="page">
      <button className="back-link" onClick={() => navigate("/inventories")}><ArrowLeft size={15} /> Inventories</button>
      <PageHeader
        title={data.inventory.name}
        subtitle={<>{data.inventory.description || "Static Ansible inventory"} · Version {data.inventory.version} · {hostCount} hosts · {groupCount} groups</>}
        actions={
          <>
            <Button variant="ghost" icon={<Pencil size={15} />} onClick={() => setPropertiesOpen(true)}>Properties</Button>
            <Button variant="secondary" icon={<Wifi size={15} />} onClick={() => setTestOpen(true)}>Test host</Button>
            <Button variant="secondary" icon={<Fingerprint size={15} />} onClick={() => setTrustOpen([...data.parsed.host_order])}>SSH host keys</Button>
            <Button variant="secondary" icon={<ShieldCheck size={15} />} onClick={() => setValidateOpen(true)}>Validate</Button>
            <div className="dropdown">
              <Button variant="secondary" icon={<Download size={15} />} onClick={() => void downloadFile(`/api/v1/inventories/${id}/export?format=yaml`, `${data.inventory.name}.yml`)}>Export YAML</Button>
              <Button variant="ghost" onClick={() => void downloadFile(`/api/v1/inventories/${id}/export?format=ini`, `${data.inventory.name}.ini`)}>INI</Button>
            </div>
            <Button variant="primary" icon={<Save size={15} />} loading={saving} disabled={!contentDirty} onClick={() => void save()}>Save</Button>
          </>
        }
      />
      {error && <ErrorBanner message={error} onRetry={conflict ? () => void load() : undefined} />}
      <div className="tabs inventory-tabs">
        <button className={tab === "visual" ? "active" : ""} onClick={() => switchTab("visual")}><Database size={15} /> Visual editor</button>
        <button className={tab === "yaml" ? "active" : ""} onClick={() => switchTab("yaml")}>YAML editor</button>
        <button className={tab === "credentials" ? "active" : ""} onClick={() => switchTab("credentials")}><KeyRound size={15} /> Credentials</button>
        {contentDirty && <span className="unsaved-indicator">Unsaved changes</span>}
      </div>
      {tab === "visual" && (
        <div className="inventory-tree-layout">
          <Card className="inventory-tree-card">
            <div className="card-heading">
              <div><h2>Group and host tree</h2><p>All variables remain plain Ansible inventory variables.</p></div>
              <Button size="sm" variant="secondary" icon={<Plus size={14} />} onClick={() => setEdit({ kind: "add-group", path: [], parent: "all" })}>Add group</Button>
            </div>
            <div className="inventory-tree">
              <GroupNode
                group={model.all}
                name="all"
                path={[]}
                root
                onEditVars={editGroupVars}
                onAddGroup={(path, parent) => setEdit({ kind: "add-group", path, parent })}
                onAddHost={(path, group) => setEdit({ kind: "add-host", path, group })}
                onRenameGroup={(path, groupName) => setEdit({ kind: "rename-group", path, name: groupName })}
                onDeleteGroup={(path, groupName) => setDeleteGroup({ path, name: groupName })}
                onEditHost={(path, host) => {
                  const group = groupAt(model, path);
                  if (!group) return;
                  setEdit({ kind: "host-vars", path, host, value: JSON.stringify(group.hosts?.[host] || {}, null, 2) });
                }}
                onDeleteHost={(path, host) => setDeleteHost({ path, host })}
                onTrustHost={(host) => setTrustOpen([host])}
              />
            </div>
          </Card>
          <Card className="inventory-summary-card">
            <h2>Snapshot</h2>
            <dl className="detail-list">
              <div><dt>Name</dt><dd>{data.inventory.name}</dd></div>
              <div><dt>Format</dt><dd>YAML canonical</dd></div>
              <div><dt>Hosts</dt><dd>{hostCount}</dd></div>
              <div><dt>Groups</dt><dd>{groupCount}</dd></div>
              <div><dt>Updated</dt><dd>{formatDate(data.inventory.updated_at)}</dd></div>
            </dl>
            <div className="info-box small">Changes are validated by the server before they are stored. Group cycles and duplicate group names are rejected.</div>
          </Card>
        </div>
      )}
      {tab === "yaml" && (
        <Card>
          <div className="card-heading"><div><h2>YAML inventory</h2><p>Direct editing for advanced structures. Saving replaces the canonical inventory.</p></div></div>
          <CodeEditor value={yaml} onChange={(value) => { setYaml(value); setContentDirty(true); }} height="620px" />
        </Card>
      )}
      {tab === "credentials" && (
        <InventoryCredentials inventory={data.inventory} credentialAssignments={data.credentials} parsed={data.parsed} onSaved={() => void load()} />
      )}
      {edit && (
        <VisualEditModal
          state={edit}
          model={model}
          onClose={() => setEdit(null)}
          onApply={(next) => { setModel(next); setContentDirty(true); setEdit(null); }}
        />
      )}
      {propertiesOpen && (
        <Modal open onClose={() => setPropertiesOpen(false)} title="Inventory properties" footer={<><Button variant="ghost" onClick={() => setPropertiesOpen(false)}>Cancel</Button><Button variant="primary" onClick={() => { setContentDirty(true); setPropertiesOpen(false); }}>Apply</Button></>}>
          <div className="form-grid">
            <Field label="Name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
            <Field label="Description"><textarea className="input" rows={3} value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
          </div>
        </Modal>
      )}
      {validateOpen && <ValidateModal inventoryID={id} onClose={() => setValidateOpen(false)} />}
      {testOpen && <TestHostModal inventoryID={id} parsed={data.parsed} onClose={() => setTestOpen(false)} />}
      {trustOpen && <TrustHostKeysModal inventoryID={id} parsed={data.parsed} initialHosts={trustOpen} onClose={() => setTrustOpen(null)} />}
      {deleteGroup && (
        <ConfirmDialog
          open
          title={`Delete group “${deleteGroup.name}”?`}
          message="Child groups and their host entries will also be removed from this group. Hosts that are also members of other groups remain there."
          onCancel={() => setDeleteGroup(null)}
          onConfirm={() => {
            setModel((current) => {
              if (!current) return current;
              return updateAtPath(current, deleteGroup.path.slice(0, -1), (parent) => {
                if (parent.children) delete parent.children[deleteGroup.name];
              });
            });
            setContentDirty(true);
            setDeleteGroup(null);
          }}
        />
      )}
      {deleteHost && (
        <ConfirmDialog
          open
          title={`Remove host “${deleteHost.host}”?`}
          message="This removes the host from this group. If it belongs to other groups, those entries stay intact."
          onCancel={() => setDeleteHost(null)}
          onConfirm={() => {
            setModel((current) => {
              if (!current) return current;
              return updateAtPath(current, deleteHost.path, (group) => {
                if (group.hosts) delete group.hosts[deleteHost.host];
              });
            });
            setContentDirty(true);
            setDeleteHost(null);
          }}
        />
      )}
    </div>
  );
}

function normalizeGroup(group?: InventoryGroupModel): InventoryGroupModel {
  return {
    hosts: { ...(group?.hosts || {}) },
    vars: { ...(group?.vars || {}) },
    children: Object.fromEntries(Object.entries(group?.children || {}).map(([name, child]) => [name, normalizeGroup(child)]))
  };
}

function normalizeModel(model: InventoryModel): InventoryModel {
  return { all: normalizeGroup(model?.all) };
}

function GroupNode({
  group,
  name,
  path,
  root,
  onEditVars,
  onAddGroup,
  onAddHost,
  onRenameGroup,
  onDeleteGroup,
  onEditHost,
  onDeleteHost,
  onTrustHost
}: {
  group: InventoryGroupModel;
  name: string;
  path: string[];
  root?: boolean;
  onEditVars: (path: string[], group: InventoryGroupModel, name: string) => void;
  onAddGroup: (path: string[], parent: string) => void;
  onAddHost: (path: string[], group: string) => void;
  onRenameGroup: (path: string[], name: string) => void;
  onDeleteGroup: (path: string[], name: string) => void;
  onEditHost: (path: string[], host: string) => void;
  onDeleteHost: (path: string[], host: string) => void;
  onTrustHost: (host: string) => void;
}) {
  const [open, setOpen] = useState(true);
  const hosts = Object.keys(group.hosts || {});
  const children = Object.entries(group.children || {});
  const varCount = Object.keys(group.vars || {}).length;
  return (
    <div className={`tree-group ${root ? "root" : ""}`}>
      <div className="tree-group-head">
        <button className="tree-chevron" onClick={() => setOpen((value) => !value)}>{open ? <ChevronDown size={15} /> : <ChevronRight size={15} />}</button>
        <span className="group-icon"><Users size={15} /></span>
        <strong>{name}</strong>
        <span className="tree-counts">{hosts.length} hosts · {children.length} children{varCount > 0 ? ` · ${varCount} vars` : ""}</span>
        <div className="tree-actions">
          <IconButton label="Edit group variables" onClick={() => onEditVars(path, group, name)}><Pencil size={14} /></IconButton>
          <IconButton label="Add host" onClick={() => onAddHost(path, name)}><Plus size={14} /></IconButton>
          <IconButton label="Add child group" onClick={() => onAddGroup(path, name)}><FolderPlus size={14} /></IconButton>
          {!root && <IconButton label="Rename group" onClick={() => onRenameGroup(path, name)}><Database size={14} /></IconButton>}
          {!root && <IconButton label="Delete group" onClick={() => onDeleteGroup(path, name)}><Trash2 size={14} /></IconButton>}
        </div>
      </div>
      {open && (
        <div className="tree-children">
          {hosts.map((host) => (
            <div key={host} className="tree-host">
              <Server size={14} />
              <span>{host}</span>
              <div className="tree-actions">
                <IconButton label="Accept SSH host key" onClick={() => onTrustHost(host)}><Fingerprint size={13} /></IconButton>
                <IconButton label="Edit host variables" onClick={() => onEditHost(path, host)}><Pencil size={13} /></IconButton>
                <IconButton label="Remove host from group" onClick={() => onDeleteHost(path, host)}><Trash2 size={13} /></IconButton>
              </div>
            </div>
          ))}
          {children.map(([childName, child]) => (
            <GroupNode
              key={childName}
              group={child}
              name={childName}
              path={[...path, childName]}
              onEditVars={onEditVars}
              onAddGroup={onAddGroup}
              onAddHost={onAddHost}
              onRenameGroup={onRenameGroup}
              onDeleteGroup={onDeleteGroup}
              onEditHost={onEditHost}
              onDeleteHost={onDeleteHost}
              onTrustHost={onTrustHost}
            />
          ))}
          {hosts.length === 0 && children.length === 0 && <div className="tree-empty">Empty group</div>}
        </div>
      )}
    </div>
  );
}

function VisualEditModal({ state, model, onClose, onApply }: { state: NonNullable<EditState>; model: InventoryModel; onClose: () => void; onApply: (model: InventoryModel) => void }) {
  const [nameValue, setNameValue] = useState(state.kind === "host-vars" ? state.host : state.kind === "add-host" ? "" : state.kind === "add-group" ? "" : state.kind === "rename-group" ? state.name : state.name);
  const [jsonValue, setJsonValue] = useState(state.kind === "group-vars" || state.kind === "host-vars" ? state.value : "{}");
  const [error, setError] = useState("");

  const getGroup = (root: InventoryModel, path: string[]): InventoryGroupModel | null => {
    let group: InventoryGroupModel | undefined = root.all;
    for (const name of path) {
      group = group?.children?.[name];
      if (!group) return null;
    }
    return group || null;
  };

  const apply = () => {
    let vars: Record<string, unknown> | null = null;
    if (state.kind === "group-vars" || state.kind === "host-vars" || state.kind === "add-host") {
      try {
        const parsed = JSON.parse(jsonValue || "{}");
        if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") throw new Error("Variables must be a JSON object.");
        vars = parsed;
      } catch (e) {
        setError(errorMessage(e));
        return;
      }
    }
    const next: InventoryModel = structuredClone(model);
    if (state.kind === "group-vars") {
      const group = getGroup(next, state.path);
      if (group) group.vars = vars || {};
    } else if (state.kind === "host-vars") {
      const group = getGroup(next, state.path);
      if (group) {
        group.hosts = group.hosts || {};
        group.hosts[state.host] = vars || {};
      }
    } else if (state.kind === "add-host") {
      const trimmed = nameValue.trim();
      if (!trimmed) { setError("Host name is required."); return; }
      if (/\s/.test(trimmed)) { setError("Host name must not contain whitespace."); return; }
      const group = getGroup(next, state.path);
      if (group) {
        group.hosts = group.hosts || {};
        group.hosts[trimmed] = vars || {};
      }
    } else if (state.kind === "add-group" || state.kind === "rename-group") {
      const trimmed = nameValue.trim();
      if (!trimmed) { setError("Group name is required."); return; }
      if (state.kind === "add-group") {
        const group = getGroup(next, state.path);
        if (!group) return;
        group.children = group.children || {};
        if (group.children[trimmed]) { setError("A child group with this name already exists."); return; }
        group.children[trimmed] = { hosts: {}, vars: {}, children: {} };
      } else {
        const parent = getGroup(next, state.path.slice(0, -1));
        const oldName = state.path[state.path.length - 1];
        if (!parent?.children?.[oldName]) return;
        if (trimmed !== oldName && parent.children[trimmed]) { setError("A sibling group with this name already exists."); return; }
        const child = parent.children[oldName];
        delete parent.children[oldName];
        parent.children[trimmed] = child;
      }
    }
    onApply(next);
  };

  const title = state.kind === "group-vars" ? `Variables in ${state.name}` : state.kind === "host-vars" ? `Variables for ${state.host}` : state.kind === "add-host" ? `Add host to ${state.group}` : state.kind === "add-group" ? `Add group under ${state.parent}` : `Rename ${state.name}`;

  return (
    <Modal open onClose={onClose} title={title} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" onClick={apply}>Apply</Button></>}>
      <div className="form-grid">
        {(state.kind === "add-host" || state.kind === "add-group" || state.kind === "rename-group") && (
          <Field label={state.kind === "add-host" ? "Host name" : "Group name"} required>
            <input className="input" autoFocus value={nameValue} onChange={(event) => setNameValue(event.target.value)} onKeyDown={(event) => event.key === "Enter" && apply()} />
          </Field>
        )}
        {(state.kind === "group-vars" || state.kind === "host-vars" || state.kind === "add-host") && (
          <Field label="Variables (JSON object)" hint="Nested objects and arrays are supported.">
            <textarea className="input mono" rows={12} value={jsonValue} onChange={(event) => setJsonValue(event.target.value)} />
          </Field>
        )}
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function InventoryCredentials({ inventory, credentialAssignments, parsed, onSaved }: { inventory: Inventory; credentialAssignments: InventoryCredentialAssignment[]; parsed: ParsedInventory; onSaved: () => void }) {
  const toast = useToast();
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [assignments, setAssignments] = useState<InventoryCredentialAssignment[]>(credentialAssignments);
  const [targetType, setTargetType] = useState<"inventory" | "group" | "host">("inventory");
  const [targetName, setTargetName] = useState("");
  const [credentialID, setCredentialID] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<{ items: Credential[] }>("/api/v1/credentials").then((response) => setCredentials(response.items)).catch((e) => setError(errorMessage(e)));
  }, []);

  useEffect(() => setAssignments(credentialAssignments), [credentialAssignments]);

  const targetOptions = targetType === "group" ? Object.keys(parsed.groups).filter((name) => name !== "all") : targetType === "host" ? parsed.host_order : [];

  const add = () => {
    const name = targetType === "inventory" ? "" : targetName;
    if (targetType !== "inventory" && !name) { setError("Choose a target."); return; }
    if (!credentialID) { setError("Choose a credential."); return; }
    if (assignments.some((item) => item.target_type === targetType && item.target_name === name && item.credential_id === credentialID)) {
      setError("This assignment already exists.");
      return;
    }
    setAssignments((current) => [...current, { target_type: targetType, target_name: name, credential_id: credentialID, priority: 0 }]);
    setCredentialID("");
    setError("");
  };

  const save = async () => {
    setSaving(true);
    try {
      await api(`/api/v1/inventories/${inventory.id}/credentials`, {
        method: "PUT",
        body: { assignments: assignments.map(({ target_type, target_name, credential_id, priority }) => ({ target_type, target_name, credential_id, priority: priority || 0 })) }
      });
      toast.push("success", "Credential assignments saved.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const credentialName = (id: string) => credentials.find((credential) => credential.id === id)?.name || id;

  return (
    <div className="detail-grid">
      <Card>
        <div className="card-heading"><div><h2>Credential assignments</h2><p>Precedence is host → group → inventory → job template, with host assignments winning.</p></div><Button variant="primary" icon={<Save size={15} />} loading={saving} onClick={() => void save()}>Save assignments</Button></div>
        {assignments.length === 0 ? <EmptyState icon={<KeyRound size={24} />} title="No credentials assigned" description="Add inventory-wide, group or host credentials below." /> : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Scope</th><th>Target</th><th>Credential</th><th /></tr></thead>
              <tbody>
                {assignments.map((assignment, index) => (
                  <tr key={`${assignment.target_type}-${assignment.target_name}-${assignment.credential_id}`}>
                    <td><span className="category-pill">{assignment.target_type}</span></td>
                    <td>{assignment.target_name || <em>entire inventory</em>}</td>
                    <td>{credentialName(assignment.credential_id)}</td>
                    <td><button className="icon-btn" onClick={() => setAssignments((current) => current.filter((_, i) => i !== index))}><Trash2 size={15} /></button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      <Card>
        <h2>Add assignment</h2>
        <div className="form-grid">
          <Field label="Scope">
            <select className="input" value={targetType} onChange={(e) => { setTargetType(e.target.value as typeof targetType); setTargetName(""); }}>
              <option value="inventory">Entire inventory</option>
              <option value="group">Group</option>
              <option value="host">Host</option>
            </select>
          </Field>
          {targetType !== "inventory" && (
            <Field label="Target" required>
              <select className="input" value={targetName} onChange={(e) => setTargetName(e.target.value)}>
                <option value="">Choose…</option>
                {targetOptions.map((option) => <option key={option} value={option}>{option}</option>)}
              </select>
            </Field>
          )}
          <Field label="Credential" required>
            <select className="input" value={credentialID} onChange={(e) => setCredentialID(e.target.value)}>
              <option value="">Choose…</option>
              {credentials.map((credential) => <option key={credential.id} value={credential.id}>{credential.name} ({credential.type_name})</option>)}
            </select>
          </Field>
          {error && <div className="form-error">{error}</div>}
          <Button variant="secondary" icon={<Plus size={15} />} onClick={add}>Add to list</Button>
        </div>
        <div className="info-box small">The effective inventory, group and host variables are materialized into a temporary inventory for each execution. Secrets are never written to the execution log.</div>
      </Card>
    </div>
  );
}

function ValidateModal({ inventoryID, onClose }: { inventoryID: string; onClose: () => void }) {
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [environmentID, setEnvironmentID] = useState("");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ valid: boolean; output: string; error?: string } | null>(null);

  useEffect(() => {
    api<{ items: Environment[] }>("/api/v1/environments").then((response) => {
      const ready = response.items.filter((environment) => environment.status === "ready");
      setEnvironments(ready);
      if (ready[0]) setEnvironmentID(ready[0].id);
    });
  }, []);

  const run = async () => {
    setBusy(true);
    try {
      setResult(await api(`/api/v1/inventories/${inventoryID}/validate`, { method: "POST", body: { environment_id: environmentID } }));
    } catch (e) {
      setResult({ valid: false, output: errorMessage(e) });
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="Validate inventory" wide footer={<><Button variant="ghost" onClick={onClose}>Close</Button><Button variant="primary" loading={busy} onClick={() => void run()} disabled={!environmentID}>Run ansible-inventory</Button></>}>
      <div className="form-grid">
        <Field label="Runtime environment" required hint="The selected environment's ansible-inventory binary is used.">
          <select className="input" value={environmentID} onChange={(e) => setEnvironmentID(e.target.value)}>
            <option value="">Choose environment…</option>
            {environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name} · Ansible {environment.ansible_version}</option>)}
          </select>
        </Field>
        {environments.length === 0 && <div className="info-box">No ready environment found. Install Python and create an environment first.</div>}
        {result && (
          <div className={`validation-result ${result.valid ? "valid" : "invalid"}`}>
            <div className="validation-head"><StatusBadge status={result.valid ? "successful" : "failed"} label={result.valid ? "Valid" : "Invalid"} /></div>
            <pre>{result.output}</pre>
          </div>
        )}
      </div>
    </Modal>
  );
}

function TrustHostKeysModal({ inventoryID, parsed, initialHosts, onClose }: { inventoryID: string; parsed: ParsedInventory; initialHosts: string[]; onClose: () => void }) {
  const toast = useToast();
  const options = initialHosts.length === parsed.host_order.length ? parsed.host_order : initialHosts;
  const [selected, setSelected] = useState<string[]>(options);
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<HostKeyResponse | null>(null);

  const toggle = (host: string) => {
    setSelected((current) => current.includes(host) ? current.filter((item) => item !== host) : [...current, host]);
  };

  const accept = async () => {
    setBusy(true);
    try {
      const response = await api<HostKeyResponse>(`/api/v1/inventories/${inventoryID}/host-keys`, {
        method: "POST",
        body: { hosts: selected }
      });
      setResult(response);
      if (response.trusted > 0) toast.push("success", `${response.trusted} host key${response.trusted === 1 ? "" : "s"} accepted.`);
      else toast.push("error", "No host keys were accepted.");
    } catch (e) {
      toast.push("error", errorMessage(e));
      setResult({ known_hosts: "", results: [], trusted: 0, failed: 0, skipped: 0 });
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open
      onClose={onClose}
      title="Accept SSH host keys"
      wide
      footer={<><Button variant="ghost" onClick={onClose}>Close</Button><Button variant="primary" loading={busy} onClick={() => void accept()} disabled={selected.length === 0}>Accept selected keys</Button></>}
    >
      <div className="form-grid">
        <div className="info-box small">
          The SSH host keys are scanned with <code>ssh-keyscan</code> and written to the Ansible service account's <code>known_hosts</code> file.
          The returned SHA-256 fingerprints should be verified against the target. Non-SSH hosts are skipped.
        </div>
        <div className="check-row">
          <span className="muted">{selected.length} of {options.length} selected</span>
          <Button size="sm" variant="ghost" onClick={() => setSelected(options)} disabled={busy}>Select all</Button>
          <Button size="sm" variant="ghost" onClick={() => setSelected([])} disabled={busy}>Clear</Button>
        </div>
        <div className="host-check-list">
          {options.map((host) => {
            const vars = parsed.hosts[host]?.variables || {};
            const address = typeof vars.ansible_host === "string" ? vars.ansible_host : host;
            const port = vars.ansible_port ?? vars.ansible_ssh_port;
            return (
              <label key={host} className="checkbox-row">
                <input type="checkbox" checked={selected.includes(host)} onChange={() => toggle(host)} disabled={busy} />
                <strong>{host}</strong>
                <span className="muted">{address}{port ? `:${port}` : ""}</span>
              </label>
            );
          })}
        </div>
        {result && (
          <div className="host-key-results">
            <div className="info-box small">
              Result: {result.trusted} accepted, {result.failed} failed, {result.skipped} skipped.
              {result.known_hosts && <> Stored in <code>{result.known_hosts}</code>.</>}
            </div>
            {result.results.map((item) => (
              <div key={item.host} className="host-key-result">
                <div className="host-key-result-head">
                  <strong>{item.host}</strong>
                  <span className="muted">{item.address || ""}{item.port ? `:${item.port}` : ""}</span>
                  <StatusBadge status={item.skipped ? "skipped" : item.ok ? "successful" : "failed"} label={item.skipped ? "Skipped" : item.ok ? "Accepted" : "Failed"} />
                </div>
                {item.fingerprints?.map((fingerprint) => <code key={fingerprint}>{fingerprint}</code>)}
                {item.error && <span className="form-error">{item.error}</span>}
              </div>
            ))}
          </div>
        )}
      </div>
    </Modal>
  );
}

function TestHostModal({ inventoryID, parsed, onClose }: { inventoryID: string; parsed: ParsedInventory; onClose: () => void }) {
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [environmentID, setEnvironmentID] = useState("");
  const [host, setHost] = useState(parsed.host_order[0] || "");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; output: string; duration_ms?: number; error?: string } | null>(null);

  useEffect(() => {
    api<{ items: Environment[] }>("/api/v1/environments").then((response) => {
      const ready = response.items.filter((environment) => environment.status === "ready");
      setEnvironments(ready);
      if (ready[0]) setEnvironmentID(ready[0].id);
    });
  }, []);

  const run = async () => {
    setBusy(true);
    try {
      setResult(await api(`/api/v1/inventories/${inventoryID}/test`, { method: "POST", body: { host, environment_id: environmentID } }));
    } catch (e) {
      setResult({ ok: false, output: errorMessage(e) });
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="Test host connectivity" wide footer={<><Button variant="ghost" onClick={onClose}>Close</Button><Button variant="primary" loading={busy} onClick={() => void run()} disabled={!host || !environmentID}>Ping host</Button></>}>
      <div className="form-grid">
        <div className="form-grid two">
          <Field label="Host" required>
            <select className="input" value={host} onChange={(e) => setHost(e.target.value)}>
              {parsed.host_order.map((name) => <option key={name} value={name}>{name}</option>)}
            </select>
          </Field>
          <Field label="Runtime environment" required>
            <select className="input" value={environmentID} onChange={(e) => setEnvironmentID(e.target.value)}>
              <option value="">Choose environment…</option>
              {environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name} · Ansible {environment.ansible_version}</option>)}
            </select>
          </Field>
        </div>
        <div className="info-box small">The connection test runs <code>ansible -m ping</code> with the most specific inventory credential assignment.</div>
        {result && (
          <div className={`validation-result ${result.ok ? "valid" : "invalid"}`}>
            <div className="validation-head"><StatusBadge status={result.ok ? "successful" : "failed"} label={result.ok ? `Reachable in ${result.duration_ms ?? 0}ms` : "Connection failed"} /></div>
            <pre>{result.output}</pre>
          </div>
        )}
      </div>
    </Modal>
  );
}

