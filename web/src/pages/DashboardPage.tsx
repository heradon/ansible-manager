import { useCallback, useEffect, useState } from "react";
import { Link, useNavigate } from "react-router-dom";
import {
  Activity,
  AlertTriangle,
  ArrowRight,
  CalendarClock,
  CheckCircle2,
  Clock3,
  FolderGit2,
  Layers3,
  PlayCircle,
  Plus,
  Rocket,
  Settings2,
  Sparkles,
  Star,
  XCircle
} from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage } from "../api";
import type { DashboardData, JobTemplate } from "../types";
import { Button, Card, EmptyState, ErrorBanner, formatDate, formatRelative, Loading, PageHeader, StatusBadge, useToast } from "../components/ui";
import { JobTable } from "../components/JobTable";
import { RunTemplateModal } from "../components/RunTemplateModal";

export function DashboardPage() {
  const { user } = useAuth();
  const navigate = useNavigate();
  const toast = useToast();
  const [data, setData] = useState<DashboardData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [running, setRunning] = useState<JobTemplate | null>(null);

  const load = useCallback(async () => {
    try {
      setData(await api<DashboardData>("/api/v1/dashboard"));
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
    const timer = window.setInterval(load, 20_000);
    return () => window.clearInterval(timer);
  }, [load]);

  const toggleFavorite = async (template: JobTemplate) => {
    try {
      await api(`/api/v1/job-templates/${template.id}/favorite`, { method: template.favorite ? "DELETE" : "POST" });
      setData((current) =>
        current
          ? { ...current, quick_launch: current.quick_launch.map((item) => item.id === template.id ? { ...item, favorite: !item.favorite } : item) }
          : current
      );
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  if (loading) return <Loading label="Loading your workspace…" />;
  if (error) return <ErrorBanner message={error} onRetry={() => void load()} />;
  if (!data) return null;
  const isAdmin = user?.role === "admin";
  const hasTemplates = data.quick_launch.length > 0;
  const hour = new Date().getHours();
  const greeting = hour < 12 ? "Good morning" : hour < 18 ? "Good afternoon" : "Good evening";

  return (
    <div className="page dashboard">
      <PageHeader
        title={<>{greeting}, {user?.username}.</>}
        subtitle="Everything that is running, waiting and coming up — in one place."
        actions={isAdmin ? <Button variant="primary" icon={<Plus size={16} />} onClick={() => navigate("/templates?new=1")}>New job template</Button> : undefined}
      />
      <div className="stat-grid">
        <button className="stat-card stat-running" onClick={() => navigate("/jobs?status=running")}>
          <span className="stat-icon"><Activity size={20} /></span>
          <span><small>Running now</small><strong>{data.counts.running}</strong></span>
        </button>
        <button className="stat-card stat-queued" onClick={() => navigate("/jobs?status=queued")}>
          <span className="stat-icon"><Clock3 size={20} /></span>
          <span><small>Waiting</small><strong>{data.counts.queued}</strong></span>
        </button>
        <button className="stat-card stat-ok" onClick={() => navigate("/history?status=successful")}>
          <span className="stat-icon"><CheckCircle2 size={20} /></span>
          <span><small>Successful</small><strong>{data.counts.successful}</strong></span>
        </button>
        <button className="stat-card stat-bad" onClick={() => navigate("/history?status=failed")}>
          <span className="stat-icon"><XCircle size={20} /></span>
          <span><small>Failures</small><strong>{data.counts.failed}</strong></span>
        </button>
      </div>

      <div className="dashboard-grid">
        <div className="dashboard-main">
          <Card className="quick-launch-card">
            <div className="card-heading">
              <div><h2>Quick Launch</h2><p>Prepared automation, ready for you.</p></div>
              <Sparkles size={18} className="heading-icon" />
            </div>
            {hasTemplates ? (
              <div className="quick-grid">
                {data.quick_launch.map((template) => (
                  <article key={template.id} className="quick-card">
                    <div className="quick-card-top">
                      <span className="category-pill">{template.category || "General"}</span>
                      <button
                        className={`favorite-toggle ${template.favorite ? "active" : ""}`}
                        onClick={() => void toggleFavorite(template)}
                        aria-label={template.favorite ? "Remove favorite" : "Add favorite"}
                      >
                        <Star size={16} fill={template.favorite ? "currentColor" : "none"} />
                      </button>
                    </div>
                    <button className="quick-card-body" onClick={() => template.can_run ? setRunning(template) : navigate(`/templates/${template.id}`)}>
                      <h3>{template.name}</h3>
                      <p>{template.description || "No description provided."}</p>
                      <div className="quick-meta">
                        <span><FolderGit2 size={13} />{template.project_name}</span>
                        <span><Layers3 size={13} />{template.inventory_name || "No inventory"}</span>
                      </div>
                    </button>
                    <div className="quick-card-actions">
                      {template.can_run ? (
                        <Button size="sm" variant="primary" icon={<Rocket size={14} />} onClick={() => setRunning(template)}>Run</Button>
                      ) : (
                        <Button size="sm" variant="secondary" onClick={() => navigate(`/templates/${template.id}`)}>View</Button>
                      )}
                      <button className="text-button" onClick={() => navigate(`/templates/${template.id}`)}>Details <ArrowRight size={13} /></button>
                    </div>
                  </article>
                ))}
              </div>
            ) : (
              <EmptyState
                icon={<Rocket size={26} />}
                title={isAdmin ? "Create your first job template" : "No playbooks shared with you yet"}
                description={isAdmin ? "Job templates turn a prepared Ansible project into a one-click operation for your team." : "An administrator needs to grant your account access to a job template."}
                action={isAdmin ? <Button variant="primary" onClick={() => navigate("/templates?new=1")}>Create job template</Button> : undefined}
              />
            )}
          </Card>

          <Card>
            <div className="card-heading">
              <div><h2>Recent executions</h2><p>The latest activity across your playbooks.</p></div>
              <Link className="text-button" to="/history">View history <ArrowRight size={14} /></Link>
            </div>
            {data.recent_jobs.length > 0 ? (
              <JobTable jobs={data.recent_jobs} compact onChanged={load} />
            ) : (
              <EmptyState icon={<PlayCircle size={26} />} title="No executions yet" description="Start a job template to see live Ansible output here." />
            )}
          </Card>
        </div>

        <aside className="dashboard-side">
          {isAdmin && (
            <Card className="setup-checklist">
              <div className="card-heading"><div><h2>Workspace setup</h2><p>Get the essentials in place.</p></div><Settings2 size={17} className="heading-icon" /></div>
              <Link to="/environments" className="checklist-row"><span>1</span><div><strong>Runtime environment</strong><small>Portable Python + Ansible</small></div><ArrowRight size={14} /></Link>
              <Link to="/inventories" className="checklist-row"><span>2</span><div><strong>Inventory</strong><small>Hosts, groups and credentials</small></div><ArrowRight size={14} /></Link>
              <Link to="/projects" className="checklist-row"><span>3</span><div><strong>Project & playbook</strong><small>Import or write your automation</small></div><ArrowRight size={14} /></Link>
              <Link to="/credentials" className="checklist-row"><span>4</span><div><strong>Credentials</strong><small>Encrypted connection secrets</small></div><ArrowRight size={14} /></Link>
            </Card>
          )}
          <Card>
            <div className="card-heading"><div><h2>Upcoming</h2><p>Scheduled executions.</p></div><CalendarClock size={17} className="heading-icon" /></div>
            {data.upcoming.length > 0 ? (
              <div className="upcoming-list">
                {data.upcoming.map((schedule) => (
                  <Link to="/schedules" key={schedule.id} className="upcoming-row">
                    <span className="upcoming-icon"><CalendarClock size={16} /></span>
                    <span><strong>{schedule.name}</strong><small>{schedule.template_name}</small></span>
                    <span className="upcoming-time">{formatRelative(schedule.next_run_at)}</span>
                  </Link>
                ))}
              </div>
            ) : (
              <div className="side-empty">No upcoming scheduled runs.</div>
            )}
          </Card>
          <Card>
            <div className="card-heading"><div><h2>Notifications</h2><p>Recent workspace events.</p></div><AlertTriangle size={17} className="heading-icon" /></div>
            {data.notifications.length > 0 ? (
              <div className="mini-notifications">
                {data.notifications.slice(0, 4).map((item) => (
                  <div key={item.id} className={`mini-notification level-${item.level}`}>
                    <strong>{item.title}</strong>
                    <span>{formatRelative(item.created_at)}</span>
                  </div>
                ))}
              </div>
            ) : (
              <div className="side-empty">Nothing new.</div>
            )}
          </Card>
        </aside>
      </div>
      {running && <RunTemplateModal template={running} onClose={() => setRunning(null)} />}
    </div>
  );
}
