import { useCallback, useEffect, useRef, useState } from "react";
import { NavLink, Outlet, useLocation, useNavigate } from "react-router-dom";
import {
  Activity,
  Bell,
  BookOpenText,
  Boxes,
  ChevronDown,
  Clock3,
  Cpu,
  Database,
  FolderGit2,
  Gauge,
  KeyRound,
  LayoutDashboard,
  Menu,
  Moon,
  PackageSearch,
  Search,
  Settings,
  ShieldCheck,
  Sun,
  Users,
  X
} from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage } from "../api";
import type { Job, JobTemplate, Notification, Page } from "../types";
import {
  Button,
  Field,
  formatRelative,
  Loading,
  Modal,
  useToast
} from "../components/ui";

const operatorNav = [
  { to: "/", label: "Dashboard", icon: LayoutDashboard, end: true },
  { to: "/jobs", label: "Jobs", icon: Activity },
  { to: "/schedules", label: "Schedules", icon: Clock3 },
  { to: "/history", label: "History", icon: Gauge }
];

const adminNav = [
  { to: "/templates", label: "Job templates", icon: BookOpenText },
  { to: "/inventories", label: "Inventories", icon: Database },
  { to: "/projects", label: "Projects", icon: FolderGit2 },
  { to: "/environments", label: "Environments", icon: Cpu },
  { to: "/galaxy", label: "Galaxy", icon: PackageSearch },
  { to: "/credentials", label: "Credentials", icon: KeyRound },
  { to: "/users", label: "Users", icon: Users },
  { to: "/settings", label: "Settings", icon: Settings }
];

export function Layout() {
  const { user, logout, theme, toggleTheme, setupStatus } = useAuth();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [passwordOpen, setPasswordOpen] = useState(false);
  const [notificationsOpen, setNotificationsOpen] = useState(false);
  const [unread, setUnread] = useState(0);
  const location = useLocation();
  const navigate = useNavigate();
  const isAdmin = user?.role === "admin";

  useEffect(() => {
    setMobileOpen(false);
    setSearchOpen(false);
    setProfileOpen(false);
    setNotificationsOpen(false);
  }, [location.pathname]);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setSearchOpen(true);
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);

  const loadUnread = useCallback(async () => {
    try {
      const response = await api<{ unread: number }>("/api/v1/notifications?unread=true&page_size=1");
      setUnread(response.unread || 0);
    } catch {
      // Notifications are non-critical.
    }
  }, []);

  useEffect(() => {
    void loadUnread();
    const timer = window.setInterval(loadUnread, 60_000);
    return () => window.clearInterval(timer);
  }, [loadUnread]);

  if (!user) return null;

  return (
    <div className="app-shell">
      <aside className={`sidebar ${mobileOpen ? "open" : ""}`}>
        <div className="brand">
          <div className="brand-mark">A</div>
          <div className="brand-copy">
            <strong>Ansible Manager</strong>
            <span>Powerful underneath.</span>
          </div>
          <button className="mobile-close" onClick={() => setMobileOpen(false)} aria-label="Close navigation">
            <X size={18} />
          </button>
        </div>
        <nav className="nav">
          <div className="nav-section-label">Workspace</div>
          {operatorNav.filter((item) => !(user.role === "viewer" && item.to === "/schedules")).map((item) => (
            <NavLink key={item.to} to={item.to} end={item.end} className={({ isActive }) => `nav-link ${isActive ? "active" : ""}`}>
              <item.icon size={18} />
              <span>{item.label}</span>
            </NavLink>
          ))}
          {isAdmin && (
            <>
              <div className="nav-section-label">Administration</div>
              {adminNav.map((item) => (
                <NavLink key={item.to} to={item.to} className={({ isActive }) => `nav-link ${isActive ? "active" : ""}`}>
                  <item.icon size={18} />
                  <span>{item.label}</span>
                </NavLink>
              ))}
            </>
          )}
        </nav>
        <div className="sidebar-footer">
          <ShieldCheck size={15} />
          <span>{user.role}</span>
          <span className="version">{setupStatus?.version}</span>
        </div>
      </aside>
      {mobileOpen && <div className="sidebar-scrim" onClick={() => setMobileOpen(false)} />}
      <div className="app-main">
        <header className="topbar">
          <div className="topbar-left">
            <button className="icon-btn mobile-menu" onClick={() => setMobileOpen(true)} aria-label="Open navigation">
              <Menu size={20} />
            </button>
            <button className="search-trigger" onClick={() => setSearchOpen(true)}>
              <Search size={16} />
              <span>Search playbooks, jobs…</span>
              <kbd>⌘K</kbd>
            </button>
          </div>
          <div className="topbar-actions">
            <button className="icon-btn" onClick={toggleTheme} title={theme === "dark" ? "Switch to light mode" : "Switch to dark mode"}>
              {theme === "dark" ? <Sun size={18} /> : <Moon size={18} />}
            </button>
            <div className="popover-wrap">
              <button
                className="icon-btn notification-button"
                onClick={() => {
                  setNotificationsOpen((v) => !v);
                  if (!notificationsOpen) void loadUnread();
                }}
                aria-label="Notifications"
              >
                <Bell size={18} />
                {unread > 0 && <span className="notification-dot">{unread > 9 ? "9+" : unread}</span>}
              </button>
              {notificationsOpen && <NotificationPanel onChanged={loadUnread} />}
            </div>
            <div className="popover-wrap">
              <button className="profile-button" onClick={() => setProfileOpen((v) => !v)}>
                <span className="avatar">{user.username.slice(0, 1).toUpperCase()}</span>
                <span className="profile-copy"><strong>{user.username}</strong><small>{user.role}</small></span>
                <ChevronDown size={15} />
              </button>
              {profileOpen && (
                <div className="popover profile-menu">
                  <button onClick={() => { setPasswordOpen(true); setProfileOpen(false); }}>Change password</button>
                  <button onClick={() => void logout()}>Sign out</button>
                </div>
              )}
            </div>
          </div>
        </header>
        <main className="content">
          <Outlet />
        </main>
      </div>
      {searchOpen && <GlobalSearch onClose={() => setSearchOpen(false)} />}
      {passwordOpen && <ChangePasswordModal onClose={() => setPasswordOpen(false)} />}
    </div>
  );
}

function NotificationPanel({ onChanged }: { onChanged: () => void }) {
  const [items, setItems] = useState<Notification[]>([]);
  const [loading, setLoading] = useState(true);
  const navigate = useNavigate();

  const load = useCallback(async () => {
    try {
      const response = await api<Page<Notification>>("/api/v1/notifications?page_size=8");
      setItems(response.items);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => { void load(); }, [load]);

  const markAll = async () => {
    await api("/api/v1/notifications/read", { method: "POST", body: { all: true } });
    setItems((current) => current.map((item) => ({ ...item, read: true })));
    onChanged();
  };

  const open = async (item: Notification) => {
    if (!item.read) {
      await api("/api/v1/notifications/read", { method: "POST", body: { ids: [item.id] } });
      onChanged();
    }
    if (item.link.startsWith("/")) navigate(item.link);
  };

  return (
    <div className="popover notification-panel">
      <div className="popover-header">
        <strong>Notifications</strong>
        <button className="text-button" onClick={() => void markAll()}>Mark all read</button>
      </div>
      {loading ? <Loading /> : items.length === 0 ? (
        <div className="popover-empty">No notifications yet.</div>
      ) : (
        <div className="notification-list">
          {items.map((item) => (
            <button key={item.id} className={`notification-item ${item.read ? "" : "unread"}`} onClick={() => void open(item)}>
              <span className={`notification-indicator level-${item.level}`} />
              <span>
                <strong>{item.title}</strong>
                <small>{item.body}</small>
                <em>{formatRelative(item.created_at)}</em>
              </span>
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

function GlobalSearch({ onClose }: { onClose: () => void }) {
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(false);
  const [result, setResult] = useState<{ templates: JobTemplate[]; jobs: Job[]; projects: { id: string; name: string; description: string }[] } | null>(null);
  const [error, setError] = useState("");
  const inputRef = useRef<HTMLInputElement>(null);
  const navigate = useNavigate();

  useEffect(() => {
    inputRef.current?.focus();
  }, []);

  useEffect(() => {
    if (query.trim().length < 2) {
      setResult(null);
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(async () => {
      setLoading(true);
      try {
        const response = await api<{ templates: JobTemplate[]; jobs: Job[]; projects: { id: string; name: string; description: string }[] }>(
          `/api/v1/search?q=${encodeURIComponent(query.trim())}`,
          { signal: controller.signal }
        );
        setResult(response);
        setError("");
      } catch (e) {
        if (!controller.signal.aborted) setError(errorMessage(e));
      } finally {
        setLoading(false);
      }
    }, 250);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [query]);

  const go = (path: string) => {
    onClose();
    navigate(path);
  };

  return (
    <div className="search-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div className="search-panel">
        <div className="search-input-row">
          <Search size={20} />
          <input ref={inputRef} value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search playbooks, jobs and projects…" />
          <button className="icon-btn" onClick={onClose}><X size={18} /></button>
        </div>
        <div className="search-results">
          {loading && <Loading label="Searching…" />}
          {error && <div className="search-empty">{error}</div>}
          {!loading && query.trim().length < 2 && <div className="search-empty">Type at least two characters.</div>}
          {!loading && result && (
            <>
              {result.templates.length > 0 && (
                <div className="search-group">
                  <h4>Playbooks & templates</h4>
                  {result.templates.map((template) => (
                    <button key={template.id} onClick={() => go(`/templates/${template.id}`)}>
                      <BookOpenText size={16} />
                      <span><strong>{template.name}</strong><small>{template.project_name} · {template.playbook_entrypoint}</small></span>
                    </button>
                  ))}
                </div>
              )}
              {result.jobs.length > 0 && (
                <div className="search-group">
                  <h4>Jobs</h4>
                  {result.jobs.map((job) => (
                    <button key={job.id} onClick={() => go(`/jobs/${job.id}`)}>
                      <Activity size={16} />
                      <span><strong>{job.name}</strong><small>{job.status} · {job.playbook_entrypoint} · {formatRelative(job.created_at)}</small></span>
                    </button>
                  ))}
                </div>
              )}
              {result.projects.length > 0 && (
                <div className="search-group">
                  <h4>Projects</h4>
                  {result.projects.map((project) => (
                    <button key={project.id} onClick={() => go(`/projects/${project.id}`)}>
                      <FolderGit2 size={16} />
                      <span><strong>{project.name}</strong><small>{project.description}</small></span>
                    </button>
                  ))}
                </div>
              )}
              {result.templates.length === 0 && result.jobs.length === 0 && result.projects.length === 0 && (
                <div className="search-empty">No matches for “{query}”.</div>
              )}
            </>
          )}
        </div>
      </div>
    </div>
  );
}

function ChangePasswordModal({ onClose }: { onClose: () => void }) {
  const toast = useToast();
  const [current, setCurrent] = useState("");
  const [next, setNext] = useState("");
  const [confirm, setConfirm] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    if (next !== confirm) {
      setError("The new passwords do not match.");
      return;
    }
    setBusy(true);
    setError("");
    try {
      await api("/api/v1/auth/password", { method: "POST", body: { current_password: current, new_password: next } });
      toast.push("success", "Password updated. Other sessions were signed out.");
      onClose();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="Change password" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" onClick={() => void submit()} loading={busy}>Update password</Button></>}>
      <div className="form-grid">
        <Field label="Current password" required><input className="input" type="password" value={current} onChange={(e) => setCurrent(e.target.value)} autoComplete="current-password" /></Field>
        <Field label="New password" required hint="At least 10 characters."><input className="input" type="password" value={next} onChange={(e) => setNext(e.target.value)} autoComplete="new-password" /></Field>
        <Field label="Repeat new password" required><input className="input" type="password" value={confirm} onChange={(e) => setConfirm(e.target.value)} autoComplete="new-password" /></Field>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

export { Boxes };

