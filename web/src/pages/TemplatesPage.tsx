import { useCallback, useEffect, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { BookOpenText, Pencil, Play, Plus, Search, Star, Trash2 } from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage, qs } from "../api";
import type { JobTemplate, Page } from "../types";
import { Button, EmptyState, ErrorBanner, Loading, PageHeader, Pagination, useToast } from "../components/ui";
import { TemplateEditorModal } from "../components/TemplateEditorModal";
import { RunTemplateModal } from "../components/RunTemplateModal";

export function TemplatesPage() {
  const { user } = useAuth();
  const toast = useToast();
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const [templates, setTemplates] = useState<JobTemplate[]>([]);
  const [categories, setCategories] = useState<{ name: string; count: number }[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [query, setQuery] = useState("");
  const [category, setCategory] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<JobTemplate | "new" | null>(null);
  const [running, setRunning] = useState<JobTemplate | null>(null);
  const pageSize = 24;
  const isAdmin = user?.role === "admin";

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api<Page<JobTemplate>>(`/api/v1/job-templates${qs({ page, page_size: pageSize, q: query, category })}`);
      setTemplates(response.items);
      setTotal(response.total || 0);
      const cats = await api<{ items: { name: string; count: number }[] }>("/api/v1/template-categories");
      setCategories(cats.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [page, query, category]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    if (searchParams.get("new") === "1" && isAdmin) {
      setEditing("new");
      const next = new URLSearchParams(searchParams);
      next.delete("new");
      setSearchParams(next, { replace: true });
    }
  }, [searchParams, setSearchParams, isAdmin]);

  const favorite = async (template: JobTemplate) => {
    try {
      await api(`/api/v1/job-templates/${template.id}/favorite`, { method: template.favorite ? "DELETE" : "POST" });
      setTemplates((current) => current.map((item) => item.id === template.id ? { ...item, favorite: !item.favorite } : item));
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  const remove = async (template: JobTemplate) => {
    if (!window.confirm(`Delete job template "${template.name}"? Existing job history is kept, but schedules for this template will be removed.`)) return;
    try {
      await api(`/api/v1/job-templates/${template.id}`, { method: "DELETE" });
      toast.push("success", "Job template deleted.");
      void load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  return (
    <div className="page">
      <PageHeader
        title="Job templates"
        subtitle="The simple surface for your operators. Curate runtime, inventory and parameters once."
        actions={isAdmin ? <Button variant="primary" icon={<Plus size={16} />} onClick={() => setEditing("new")}>New template</Button> : undefined}
      />
      <div className="filter-bar">
        <div className="input-with-icon"><Search size={16} /><input className="input" placeholder="Search templates…" value={query} onChange={(e) => { setQuery(e.target.value); setPage(1); }} /></div>
        <select className="input compact" value={category} onChange={(e) => { setCategory(e.target.value); setPage(1); }}>
          <option value="">All categories</option>
          {categories.map((item) => <option key={item.name} value={item.name}>{item.name} ({item.count})</option>)}
        </select>
      </div>
      {error ? <ErrorBanner message={error} onRetry={() => void load()} /> : loading && templates.length === 0 ? <Loading /> : templates.length === 0 ? (
        <EmptyState
          icon={<BookOpenText size={28} />}
          title="No job templates found"
          description={isAdmin ? "Create a template to give operators a one-click way to run a playbook." : "No templates have been shared with you."}
          action={isAdmin ? <Button variant="primary" onClick={() => setEditing("new")}>Create template</Button> : undefined}
        />
      ) : (
        <>
          <div className="template-grid">
            {templates.map((template) => (
              <article key={template.id} className="template-card">
                <div className="template-card-head">
                  <span className="category-pill">{template.category}</span>
                  <button className={`favorite-toggle ${template.favorite ? "active" : ""}`} onClick={() => void favorite(template)} aria-label="Toggle favorite">
                    <Star size={16} fill={template.favorite ? "currentColor" : "none"} />
                  </button>
                </div>
                <button className="template-card-main" onClick={() => navigate(`/templates/${template.id}`)}>
                  <h3>{template.name}</h3>
                  <p>{template.description || "No description."}</p>
                  <div className="template-meta">
                    <span>{template.project_name}</span>
                    <span>{template.inventory_name || "No inventory"}</span>
                    <span>{template.environment_name || "No runtime"}</span>
                  </div>
                </button>
                <div className="template-card-foot">
                  <div className="template-stats">
                    <span>{template.params.length} parameter{template.params.length === 1 ? "" : "s"}</span>
                    <span>{template.timeout_seconds}s timeout</span>
                  </div>
                  <div className="row-actions">
                    {isAdmin && <Button size="sm" variant="ghost" icon={<Pencil size={14} />} onClick={() => setEditing(template)}>Edit</Button>}
                    {isAdmin && <button className="icon-btn" title="Delete template" onClick={() => void remove(template)}><Trash2 size={15} /></button>}
                    {template.can_run && <Button size="sm" variant="primary" icon={<Play size={14} />} onClick={() => setRunning(template)}>Run</Button>}
                  </div>
                </div>
              </article>
            ))}
          </div>
          <Pagination page={page} pageSize={pageSize} total={total} onChange={setPage} />
        </>
      )}
      {editing && (
        <TemplateEditorModal
          template={editing === "new" ? undefined : editing}
          onClose={() => setEditing(null)}
          onSaved={(saved) => { setEditing(null); void load(); navigate(`/templates/${saved.id}`); }}
        />
      )}
      {running && <RunTemplateModal template={running} onClose={() => setRunning(null)} />}
    </div>
  );
}
