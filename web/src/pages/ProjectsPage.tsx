import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { FileArchive, FolderGit2, GitBranch, Plus, RefreshCw, Search } from "lucide-react";
import { api, errorMessage, qs } from "../api";
import type { Credential, Page, Project } from "../types";
import { Button, EmptyState, ErrorBanner, Field, formatDate, Loading, Modal, PageHeader, Pagination, StatusBadge, useToast } from "../components/ui";

export function ProjectsPage() {
  const navigate = useNavigate();
  const toast = useToast();
  const [items, setItems] = useState<Project[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [query, setQuery] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [createOpen, setCreateOpen] = useState(false);
  const [importOpen, setImportOpen] = useState(false);
  const pageSize = 25;

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const response = await api<Page<Project>>(`/api/v1/projects${qs({ page, page_size: pageSize, q: query })}`);
      setItems(response.items);
      setTotal(response.total || 0);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [page, query]);

  useEffect(() => { void load(); }, [load]);

  const sync = async (project: Project) => {
    try {
      await api(`/api/v1/projects/${project.id}/sync`, { method: "POST" });
      toast.push("success", "Repository synchronized.");
      void load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  return (
    <div className="page">
      <PageHeader
        title="Projects"
        subtitle="Versioned Ansible content with internal Git history, ZIP import and optional upstream Git synchronisation."
        actions={<><Button variant="secondary" icon={<FileArchive size={15} />} onClick={() => setImportOpen(true)}>Import ZIP</Button><Button variant="primary" icon={<Plus size={16} />} onClick={() => setCreateOpen(true)}>New project</Button></>}
      />
      <div className="filter-bar"><div className="input-with-icon"><Search size={16} /><input className="input" placeholder="Search projects…" value={query} onChange={(e) => { setQuery(e.target.value); setPage(1); }} /></div></div>
      {error ? <ErrorBanner message={error} onRetry={() => void load()} /> : loading && items.length === 0 ? <Loading /> : items.length === 0 ? (
        <EmptyState icon={<FolderGit2 size={28} />} title="No projects yet" description="Create a local project, import a ZIP archive, or connect a Git repository." action={<Button variant="primary" onClick={() => setCreateOpen(true)}>Create project</Button>} />
      ) : (
        <>
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Project</th><th>Source</th><th>Playbooks</th><th>Templates</th><th>Git state</th><th>Updated</th><th /></tr></thead>
              <tbody>
                {items.map((project) => (
                  <tr key={project.id} className="clickable" onClick={() => navigate(`/projects/${project.id}`)}>
                    <td><strong>{project.name}</strong><div className="subtle">{project.description || "No description"}</div>{project.last_sync_error && <div className="inline-warning"><StatusBadge status="error" /> {project.last_sync_error}</div>}</td>
                    <td><span className="category-pill">{project.source_type === "git" ? <><GitBranch size={12} /> Git</> : "Local"}</span></td>
                    <td>{project.playbook_count}</td>
                    <td>{project.template_count}</td>
                    <td>{project.source_type === "git" ? <>{project.git_branch}{project.sync_enabled ? <div className="subtle">scheduled · {project.sync_cron}</div> : null}</> : <span className="subtle">{project.head ? project.head.slice(0, 8) : "empty"}{project.dirty ? " · changed" : ""}</span>}</td>
                    <td>{formatDate(project.updated_at)}</td>
                    <td>{project.source_type === "git" && <button className="icon-btn" title="Sync now" onClick={(event) => { event.stopPropagation(); void sync(project); }}><RefreshCw size={15} /></button>}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          <Pagination page={page} pageSize={pageSize} total={total} onChange={setPage} />
        </>
      )}
      {createOpen && <CreateProjectModal onClose={() => setCreateOpen(false)} onCreated={(project) => { setCreateOpen(false); navigate(`/projects/${project.id}`); }} />}
      {importOpen && <ImportProjectModal onClose={() => setImportOpen(false)} onImported={(project) => { setImportOpen(false); navigate(`/projects/${project.id}`); }} />}
    </div>
  );
}

function CreateProjectModal({ onClose, onCreated }: { onClose: () => void; onCreated: (project: Project) => void }) {
  const toast = useToast();
  const [source, setSource] = useState<"local" | "git">("local");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [gitURL, setGitURL] = useState("");
  const [branch, setBranch] = useState("main");
  const [credentialID, setCredentialID] = useState("");
  const [syncCron, setSyncCron] = useState("");
  const [syncEnabled, setSyncEnabled] = useState(false);
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<{ items: Credential[] }>("/api/v1/credentials").then((response) =>
      setCredentials(response.items.filter((credential) => ["git", "git_token", "ssh_key"].includes(credential.type)))
    ).catch(() => undefined);
  }, []);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const project = await api<Project>("/api/v1/projects", {
        method: "POST",
        body: {
          name,
          description,
          source_type: source,
          git_url: source === "git" ? gitURL : "",
          git_branch: branch,
          git_credential_id: credentialID,
          sync_cron: source === "git" ? syncCron : "",
          sync_enabled: source === "git" ? syncEnabled : false
        }
      });
      toast.push("success", "Project created.");
      onCreated(project);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="New project" wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>{source === "git" ? "Clone project" : "Create project"}</Button></>}>
      <div className="form-grid">
        <div className="segmented">
          <button className={source === "local" ? "active" : ""} onClick={() => setSource("local")}>Local project</button>
          <button className={source === "git" ? "active" : ""} onClick={() => setSource("git")}>Git repository</button>
        </div>
        <Field label="Name" required><input className="input" autoFocus value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="Description"><textarea className="input" rows={2} value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        {source === "git" && (
          <>
            <Field label="Repository URL" required hint="HTTPS, SSH or git:// URL. Use a stored credential for private repositories.">
              <input className="input" value={gitURL} onChange={(e) => setGitURL(e.target.value)} placeholder="https://github.com/org/ansible-project.git" />
            </Field>
            <div className="form-grid two">
              <Field label="Branch" required><input className="input" value={branch} onChange={(e) => setBranch(e.target.value)} /></Field>
              <Field label="Git credential">
                <select className="input" value={credentialID} onChange={(e) => setCredentialID(e.target.value)}>
                  <option value="">None (public / SSH agent)</option>
                  {credentials.map((credential) => <option key={credential.id} value={credential.id}>{credential.name} ({credential.type_name})</option>)}
                </select>
              </Field>
            </div>
            <div className="form-grid two">
              <Field label="Scheduled sync (cron)"><input className="input" value={syncCron} onChange={(e) => setSyncCron(e.target.value)} placeholder="0 * * * *" /></Field>
              <label className="checkbox-row self-end"><input type="checkbox" checked={syncEnabled} onChange={(e) => setSyncEnabled(e.target.checked)} /><span>Enable scheduled synchronisation</span></label>
            </div>
          </>
        )}
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function ImportProjectModal({ onClose, onImported }: { onClose: () => void; onImported: (project: Project) => void }) {
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    if (!file) { setError("Choose a ZIP archive."); return; }
    setBusy(true);
    setError("");
    try {
      const form = new FormData();
      form.append("name", name);
      form.append("description", description);
      form.append("file", file);
      const project = await api<Project>("/api/v1/projects/import", { method: "POST", body: form });
      toast.push("success", "Project imported.");
      onImported(project);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="Import project from ZIP" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>Import project</Button></>}>
      <div className="form-grid">
        <Field label="Project name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        <Field label="ZIP archive" required hint="Maximum 80 MB. Path traversal and symbolic links are rejected."><input className="input" type="file" accept=".zip,application/zip" onChange={(e) => setFile(e.target.files?.[0] || null)} /></Field>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}
