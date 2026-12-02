import { useCallback, useEffect, useState } from "react";
import { KeyRound, Plus, Shield, Trash2, UserCog, Users } from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage } from "../api";
import type { User } from "../types";
import {
  Button,
  Card,
  ConfirmDialog,
  EmptyState,
  ErrorBanner,
  Field,
  formatDate,
  Loading,
  Modal,
  PageHeader,
  StatusBadge,
  useToast
} from "../components/ui";

export function UsersPage() {
  const { user: me } = useAuth();
  const toast = useToast();
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<User | "new" | null>(null);
  const [deleting, setDeleting] = useState<User | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api<{ items: User[] }>("/api/v1/users");
      setUsers(response.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  if (loading) return <Loading />;

  return (
    <div className="page">
      <PageHeader
        title="Users"
        subtitle="Local accounts with exactly three roles: administrator, operator and viewer."
        actions={<Button variant="primary" icon={<Plus size={16} />} onClick={() => setEditing("new")}>New user</Button>}
      />
      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      <div className="role-cards">
        <div className="role-card"><Shield size={18} /><div><strong>Administrator</strong><span>All configuration, users, credentials, runtimes, backups and direct runs.</span></div></div>
        <div className="role-card"><UserCog size={18} /><div><strong>Operator</strong><span>Runs and schedules shared job templates within granted permissions.</span></div></div>
        <div className="role-card"><Users size={18} /><div><strong>Viewer</strong><span>Read-only dashboard, visible jobs and execution history.</span></div></div>
      </div>
      <Card>
        <div className="table-wrap">
          <table className="table">
            <thead><tr><th>User</th><th>Role</th><th>Status</th><th>Created</th><th /></tr></thead>
            <tbody>
              {users.map((user) => (
                <tr key={user.id}>
                  <td><strong>{user.username}</strong>{user.id === me?.id && <span className="you-badge">you</span>}</td>
                  <td><span className={`role-pill role-${user.role}`}>{user.role}</span></td>
                  <td><StatusBadge status={user.active ? "active" : "disabled"} label={user.active ? "Active" : "Disabled"} /></td>
                  <td>{formatDate(user.created_at)}</td>
                  <td><div className="row-actions"><button className="icon-btn" onClick={() => setEditing(user)}><UserCog size={15} /></button>{user.id !== me?.id && <button className="icon-btn" onClick={() => setDeleting(user)}><Trash2 size={15} /></button>}</div></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Card>
      {editing && <UserModal user={editing === "new" ? undefined : editing} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); void load(); }} />}
      {deleting && (
        <ConfirmDialog open title={`Delete user “${deleting.username}”?`} message="Their sessions and schedules will be removed. Job history is preserved." onCancel={() => setDeleting(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/users/${deleting.id}`, { method: "DELETE" });
            toast.push("success", "User deleted.");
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

function UserModal({ user, onClose, onSaved }: { user?: User; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [username, setUsername] = useState(user?.username || "");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState(user?.role || "operator");
  const [active, setActive] = useState(user?.active ?? true);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      if (user) {
        const body: Record<string, unknown> = { role, active };
        if (password) body.password = password;
        await api(`/api/v1/users/${user.id}`, { method: "PATCH", body });
        toast.push("success", "User updated.");
      } else {
        await api("/api/v1/users", { method: "POST", body: { username, password, role } });
        toast.push("success", "User created.");
      }
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={user ? `Edit ${user.username}` : "New user"} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>{user ? "Save user" : "Create user"}</Button></>}>
      <div className="form-grid">
        {!user && <Field label="Username" required hint="3–32 characters: letters, digits, dot, underscore, dash."><input className="input" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" /></Field>}
        <Field label={user ? "New password (optional)" : "Password"} required={!user} hint="At least 10 characters. Leave blank to keep the current password."><input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" /></Field>
        <div className="form-grid two">
          <Field label="Role" required>
            <select className="input" value={role} onChange={(e) => setRole(e.target.value as User["role"])} disabled={user?.id === undefined}>
              <option value="admin">Administrator</option>
              <option value="operator">Operator</option>
              <option value="viewer">Viewer</option>
            </select>
          </Field>
          {user && <label className="checkbox-row self-end"><input type="checkbox" checked={active} onChange={(e) => setActive(e.target.checked)} /><span>Account active</span></label>}
        </div>
        {user && password && <div className="info-box">Resetting the password revokes all sessions and API tokens for this user.</div>}
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}
