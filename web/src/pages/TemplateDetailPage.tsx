import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import {
  ArrowLeft,
  CalendarClock,
  Clock3,
  Pencil,
  Play,
  Share2,
  ShieldCheck,
  Star,
  Trash2,
  Users
} from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage, qs } from "../api";
import type { Credential, Job, JobTemplate, Page, TemplatePermission, User } from "../types";
import { Button, Card, EmptyState, ErrorBanner, formatDate, formatDuration, Loading, Modal, PageHeader, StatusBadge, useToast } from "../components/ui";
import { RunTemplateModal } from "../components/RunTemplateModal";
import { TemplateEditorModal } from "../components/TemplateEditorModal";
import { JobTable } from "../components/JobTable";

export function TemplateDetailPage() {
  const { id = "" } = useParams();
  const { user } = useAuth();
  const navigate = useNavigate();
  const toast = useToast();
  const [template, setTemplate] = useState<JobTemplate | null>(null);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [permissions, setPermissions] = useState<TemplatePermission[]>([]);
  const [jobs, setJobs] = useState<Job[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [running, setRunning] = useState(false);
  const [editing, setEditing] = useState(false);
  const [sharing, setSharing] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const isAdmin = user?.role === "admin";

  const load = useCallback(async () => {
    try {
      const response = await api<{ template: JobTemplate; credentials?: Credential[]; permissions?: TemplatePermission[] }>(`/api/v1/job-templates/${id}`);
      setTemplate(response.template);
      setCredentials(response.credentials || []);
      setPermissions(response.permissions || []);
      const jobResponse = await api<Page<Job>>(`/api/v1/jobs${qs({ template_id: id, page_size: 6 })}`);
      setJobs(jobResponse.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => { void load(); }, [load]);

  const favorite = async () => {
    if (!template) return;
    try {
      await api(`/api/v1/job-templates/${template.id}/favorite`, { method: template.favorite ? "DELETE" : "POST" });
      setTemplate({ ...template, favorite: !template.favorite });
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  const remove = async () => {
    if (!template) return;
    if (!window.confirm(`Delete "${template.name}"? Schedules for this template will also be deleted. Job history is preserved.`)) return;
    setDeleting(true);
    try {
      await api(`/api/v1/job-templates/${template.id}`, { method: "DELETE" });
      toast.push("success", "Template deleted.");
      navigate("/templates");
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setDeleting(false);
    }
  };

  if (loading) return <Loading />;
  if (error && !template) return <ErrorBanner message={error} onRetry={() => void load()} />;
  if (!template) return null;

  return (
    <div className="page">
      <button className="back-link" onClick={() => navigate(-1)}><ArrowLeft size={15} /> Back</button>
      <PageHeader
        title={<span className="title-with-favorite">{template.name}<button className={`favorite-toggle ${template.favorite ? "active" : ""}`} onClick={() => void favorite()}><Star size={18} fill={template.favorite ? "currentColor" : "none"} /></button></span>}
        subtitle={template.description || "No description provided."}
        actions={
          <>
            {isAdmin && <Button variant="ghost" icon={<Pencil size={15} />} onClick={() => setEditing(true)}>Edit</Button>}
            {isAdmin && <Button variant="ghost" icon={<Users size={15} />} onClick={() => setSharing(true)}>Sharing</Button>}
            {isAdmin && <Button variant="ghost" icon={<Trash2 size={15} />} loading={deleting} onClick={() => void remove()}>Delete</Button>}
            {template.can_run && <Button variant="primary" icon={<Play size={16} />} onClick={() => setRunning(true)}>Run job</Button>}
          </>
        }
      />
      <div className="detail-banner">
        <span className="category-pill">{template.category}</span>
        <span><Clock3 size={14} /> {formatDuration(template.timeout_seconds)} timeout</span>
        <span><ShieldCheck size={14} /> {template.allow_check_mode ? "Check mode allowed" : "Check mode locked"}</span>
        <span><CalendarClock size={14} /> Updated {formatDate(template.updated_at)}</span>
      </div>
      {template.instructions && <div className="instruction-box large">{template.instructions}</div>}
      <div className="detail-grid">
        <div className="detail-main">
          <Card>
            <h2>Configuration</h2>
            <dl className="detail-list two-column">
              <div><dt>Project</dt><dd>{template.project_name}</dd></div>
              <div><dt>Playbook</dt><dd><code>{template.playbook_entrypoint}</code></dd></div>
              <div><dt>Default inventory</dt><dd>{template.inventory_name || "—"}</dd></div>
              <div><dt>Default environment</dt><dd>{template.environment_name || "—"}</dd></div>
              <div><dt>Default targets</dt><dd><code>{template.target_groups.length ? template.target_groups.join(", ") : template.target_hosts}</code></dd></div>
              <div><dt>Created</dt><dd>{formatDate(template.created_at)}</dd></div>
            </dl>
            <div className="permission-pills">
              {template.allow_inventory_override && <span>Inventory override</span>}
              {template.allow_environment_override && <span>Runtime override</span>}
              {template.allow_target_override && <span>Target override</span>}
              {template.allow_diff_mode && <span>Diff mode</span>}
              {template.allow_verbosity && <span>Verbosity</span>}
            </div>
          </Card>
          <Card>
            <div className="card-heading"><div><h2>Operator parameters</h2><p>Graphical inputs translated into Ansible extra variables.</p></div></div>
            {template.params.length === 0 ? <div className="empty-inline">No parameters — operators simply press Run.</div> : (
              <div className="table-wrap">
                <table className="table">
                  <thead><tr><th>Label</th><th>Variable</th><th>Type</th><th>Required</th><th>Editable</th><th>Default</th></tr></thead>
                  <tbody>
                    {template.params.map((param) => (
                      <tr key={param.key}>
                        <td><strong>{param.label}</strong>{param.description && <div className="subtle">{param.description}</div>}</td>
                        <td><code>{param.extra_var || param.key}</code></td>
                        <td>{param.type}</td>
                        <td>{param.required ? "Yes" : "No"}</td>
                        <td>{param.operator_editable ? "Operator" : "Fixed"}</td>
                        <td>{param.default === undefined || param.default === null || param.default === "" ? "—" : String(param.default)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            )}
          </Card>
          <Card>
            <div className="card-heading"><div><h2>Recent jobs</h2><p>Latest executions of this template.</p></div><Link className="text-button" to={`/history?template=${template.id}`}>View all</Link></div>
            {jobs.length > 0 ? <JobTable jobs={jobs} compact onChanged={() => void load()} /> : <EmptyState icon={<Play size={24} />} title="No runs yet" description="Start this template to create the first execution." />}
          </Card>
        </div>
        <aside className="detail-side">
          <Card>
            <h2>Assigned credentials <span className="count-badge">{isAdmin ? credentials.length : template.credential_ids.length}</span></h2>
            {isAdmin ? (
              credentials.length > 0 ? credentials.map((credential) => (
                <div key={credential.id} className="credential-row"><ShieldCheck size={15} /><div><strong>{credential.name}</strong><small>{credential.type_name}</small></div></div>
              )) : <div className="side-empty">No credentials assigned.</div>
            ) : <div className="side-empty">{template.credential_ids.length} credential assignment(s) prepared by the administrator.</div>}
          </Card>
          {isAdmin && (
            <Card>
              <h2>Sharing</h2>
              {permissions.length === 0 ? <div className="side-empty">Only administrators can access this template.</div> : permissions.map((permission) => (
                <div key={permission.user_id} className="permission-row">
                  <span>{permission.username}</span>
                  <div>
                    {permission.can_run && <em>run</em>}
                    {permission.can_schedule && <em>schedule</em>}
                    {permission.can_cancel && <em>cancel</em>}
                  </div>
                </div>
              ))}
              <Button size="sm" variant="secondary" icon={<Share2 size={14} />} onClick={() => setSharing(true)}>Manage access</Button>
            </Card>
          )}
        </aside>
      </div>
      {running && <RunTemplateModal template={template} onClose={() => setRunning(false)} />}
      {editing && <TemplateEditorModal template={template} onClose={() => setEditing(false)} onSaved={(saved) => { setEditing(false); setTemplate(saved); void load(); }} />}
      {sharing && <SharingModal template={template} onClose={() => setSharing(false)} onSaved={() => { setSharing(false); void load(); }} />}
    </div>
  );
}

function SharingModal({ template, onClose, onSaved }: { template: JobTemplate; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [users, setUsers] = useState<User[]>([]);
  const [permissions, setPermissions] = useState<Record<string, TemplatePermission>>({});
  const [loading, setLoading] = useState(true);
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    Promise.all([
      api<{ items: User[] }>("/api/v1/users"),
      api<{ items: TemplatePermission[] }>(`/api/v1/job-templates/${template.id}/permissions`)
    ]).then(([userResponse, permissionResponse]) => {
      setUsers(userResponse.items.filter((user) => user.role !== "admin" && user.active));
      const map: Record<string, TemplatePermission> = {};
      for (const permission of permissionResponse.items) map[permission.user_id] = permission;
      setPermissions(map);
    }).finally(() => setLoading(false));
  }, [template.id]);

  const get = (user: User): TemplatePermission => permissions[user.id] || {
    user_id: user.id, username: user.username, can_view: false, can_run: false, can_schedule: false, can_cancel: false
  };

  const set = (user: User, patch: Partial<TemplatePermission>) => {
    setPermissions((current) => {
      const next = { ...get(user), ...patch };
      if (next.can_run || next.can_schedule || next.can_cancel) next.can_view = true;
      if (next.can_schedule) next.can_run = true;
      return { ...current, [user.id]: next };
    });
  };

  const save = async () => {
    setBusy(true);
    try {
      await api(`/api/v1/job-templates/${template.id}/permissions`, {
        method: "PUT",
        body: { items: Object.values(permissions).filter((permission) => permission.can_view) }
      });
      toast.push("success", "Template access updated.");
      onSaved();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={`Sharing — ${template.name}`} wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void save()}>Save access</Button></>}>
      {loading ? <Loading /> : users.length === 0 ? <div className="empty-inline">No operator or viewer accounts exist yet.</div> : (
        <div className="table-wrap">
          <table className="table">
            <thead><tr><th>User</th><th>View</th><th>Run</th><th>Schedule</th><th>Cancel</th></tr></thead>
            <tbody>
              {users.map((user) => {
                const permission = get(user);
                return (
                  <tr key={user.id}>
                    <td><strong>{user.username}</strong><div className="subtle">{user.role}</div></td>
                    {(["can_view", "can_run", "can_schedule", "can_cancel"] as const).map((key) => (
                      <td key={key}><input type="checkbox" checked={permission[key]} onChange={(event) => set(user, { [key]: event.target.checked })} /></td>
                    ))}
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </Modal>
  );
}
