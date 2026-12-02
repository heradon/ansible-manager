import { useCallback, useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router-dom";
import {
  ArrowLeft,
  Check,
  ChevronRight,
  Code2,
  Download,
  FileCode2,
  FilePlus2,
  Folder,
  FolderPlus,
  GitBranch,
  History,
  Pencil,
  Play,
  Plus,
  RefreshCw,
  Save,
  Settings,
  ShieldCheck,
  Trash2,
  Upload
} from "lucide-react";
import { api, downloadFile, errorMessage, qs } from "../api";
import type { Credential, Environment, GitCommit, Inventory, JobTemplate, Page, Playbook, Project, ProjectFile } from "../types";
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
import { CodeEditor } from "../components/CodeEditor";

type Tab = "files" | "playbooks" | "history" | "settings";

export function ProjectDetailPage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const toast = useToast();
  const [project, setProject] = useState<Project | null>(null);
  const [files, setFiles] = useState<ProjectFile[]>([]);
  const [playbooks, setPlaybooks] = useState<Playbook[]>([]);
  const [tab, setTab] = useState<Tab>("files");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [selectedPath, setSelectedPath] = useState("");
  const [content, setContent] = useState("");
  const [originalContent, setOriginalContent] = useState("");
  const [fileLoading, setFileLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [newFileOpen, setNewFileOpen] = useState(false);
  const [newDirOpen, setNewDirOpen] = useState(false);
  const [uploadOpen, setUploadOpen] = useState(false);
  const [playbookOpen, setPlaybookOpen] = useState<Playbook | "new" | null>(null);
  const [deletePlaybook, setDeletePlaybook] = useState<Playbook | null>(null);
  const [syntaxCheck, setSyntaxCheck] = useState<Playbook | null>(null);
  const [showDelete, setShowDelete] = useState(false);
  const [requirementsOpen, setRequirementsOpen] = useState(false);
  const dirty = content !== originalContent;

  const load = useCallback(async () => {
    try {
      const [projectData, fileData, playbookData] = await Promise.all([
        api<Project>(`/api/v1/projects/${id}`),
        api<{ items: ProjectFile[] }>(`/api/v1/projects/${id}/files`),
        api<{ items: Playbook[] }>(`/api/v1/projects/${id}/playbooks`)
      ]);
      setProject(projectData);
      setFiles(fileData.items);
      setPlaybooks(playbookData.items);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [id]);

  useEffect(() => { void load(); }, [load]);

  const selectFile = async (path: string) => {
    if (dirty && !window.confirm("Discard unsaved changes?")) return;
    setFileLoading(true);
    try {
      const response = await api<{ content: string; path: string }>(`/api/v1/projects/${id}/file?path=${encodeURIComponent(path)}`);
      setSelectedPath(path);
      setContent(response.content);
      setOriginalContent(response.content);
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setFileLoading(false);
    }
  };

  const saveFile = async () => {
    if (!selectedPath) return;
    setSaving(true);
    try {
      await api(`/api/v1/projects/${id}/file`, { method: "PUT", body: { path: selectedPath, content } });
      setOriginalContent(content);
      toast.push("success", "File saved and committed.");
      await load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const deleteFile = async () => {
    if (!selectedPath) return;
    if (!window.confirm(`Delete ${selectedPath}? This creates a new project commit.`)) return;
    try {
      await api(`/api/v1/projects/${id}/file?path=${encodeURIComponent(selectedPath)}`, { method: "DELETE" });
      setSelectedPath("");
      setContent("");
      setOriginalContent("");
      toast.push("success", "File deleted.");
      await load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  const sync = async () => {
    if (!project) return;
    try {
      await api(`/api/v1/projects/${id}/sync`, { method: "POST" });
      toast.push("success", "Repository synchronized.");
      await load();
      if (selectedPath) await selectFile(selectedPath);
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  if (loading) return <Loading label="Loading project…" />;
  if (error && !project) return <ErrorBanner message={error} onRetry={() => void load()} />;
  if (!project) return null;

  return (
    <div className="page">
      <button className="back-link" onClick={() => navigate("/projects")}><ArrowLeft size={15} /> Projects</button>
      <PageHeader
        title={project.name}
        subtitle={<>{project.description || "Ansible project"} · <code>{project.head ? project.head.slice(0, 10) : "no commits"}</code>{project.dirty ? " · uncommitted changes" : ""}</>}
        actions={
          <>
            {project.source_type === "git" && <Button variant="secondary" icon={<RefreshCw size={15} />} onClick={() => void sync()}>Sync now</Button>}
            <Button variant="primary" icon={<Plus size={15} />} onClick={() => setPlaybookOpen("new")}>Register playbook</Button>
          </>
        }
      />
      {project.last_sync_error && <ErrorBanner message={`Last Git sync failed: ${project.last_sync_error}`} />}
      {project.has_requirements && (
        <div className="requirements-banner">
          <ShieldCheck size={18} />
          <div><strong>requirements.yml detected</strong><span>Galaxy dependencies can be installed into a runtime environment.</span></div>
          <Button size="sm" variant="secondary" onClick={() => setRequirementsOpen(true)}>Install requirements</Button>
        </div>
      )}
      <div className="tabs">
        <button className={tab === "files" ? "active" : ""} onClick={() => { if (dirty && !window.confirm("Discard unsaved changes?")) return; setTab("files"); }}><Code2 size={15} /> Files</button>
        <button className={tab === "playbooks" ? "active" : ""} onClick={() => setTab("playbooks")}><Play size={15} /> Playbooks <span className="tab-count">{playbooks.length}</span></button>
        <button className={tab === "history" ? "active" : ""} onClick={() => setTab("history")}><History size={15} /> Git history</button>
        <button className={tab === "settings" ? "active" : ""} onClick={() => setTab("settings")}><Settings size={15} /> Settings</button>
      </div>
      {tab === "files" && (
        <div className="file-layout">
          <Card className="file-sidebar">
            <div className="card-heading"><div><h2>Project files</h2><p>{files.length} entries</p></div></div>
            <div className="file-actions">
              <Button size="sm" variant="secondary" icon={<FilePlus2 size={14} />} onClick={() => setNewFileOpen(true)}>File</Button>
              <Button size="sm" variant="ghost" icon={<FolderPlus size={14} />} onClick={() => setNewDirOpen(true)}>Folder</Button>
              <Button size="sm" variant="ghost" icon={<Upload size={14} />} onClick={() => setUploadOpen(true)}>Upload</Button>
            </div>
            <div className="file-list">
              {files.map((file) => (
                <div
                  key={file.path}
                  className={`file-row ${selectedPath === file.path ? "active" : ""}`}
                  style={{ paddingLeft: 10 + file.path.split("/").length * 12 }}
                  onClick={() => !file.is_dir && void selectFile(file.path)}
                  role={file.is_dir ? undefined : "button"}
                  tabIndex={file.is_dir ? undefined : 0}
                >
                  {file.is_dir ? <Folder size={14} /> : <FileCode2 size={14} />}
                  <span>{file.name}</span>
                  {!file.is_dir && <small>{file.size > 1024 ? `${Math.round(file.size / 1024)} KB` : `${file.size} B`}</small>}
                  {file.is_dir && (
                    <button
                      className="icon-btn compact"
                      title="Delete folder"
                      onClick={async (event) => {
                        event.stopPropagation();
                        if (!window.confirm(`Delete folder ${file.path} and all of its contents?`)) return;
                        try {
                          await api(`/api/v1/projects/${id}/file?path=${encodeURIComponent(file.path)}&recursive=true`, { method: "DELETE" });
                          toast.push("success", "Folder deleted.");
                          await load();
                        } catch (e) {
                          toast.push("error", errorMessage(e));
                        }
                      }}
                    >
                      <Trash2 size={12} />
                    </button>
                  )}
                </div>
              ))}
              {files.length === 0 && <div className="side-empty">No files yet.</div>}
            </div>
            {project.dirty && <div className="inline-warning"><StatusBadge status="error" label="Working tree changed" /></div>}
          </Card>
          <Card className="file-editor-card">
            {selectedPath ? (
              <>
                <div className="file-editor-head">
                  <div><strong>{selectedPath}</strong><small>{dirty ? "Unsaved changes" : "Committed content"}</small></div>
                  <div className="row-actions">
                    <Button size="sm" variant="secondary" icon={<Save size={14} />} loading={saving} disabled={!dirty} onClick={() => void saveFile()}>Save</Button>
                    <Button size="sm" variant="ghost" icon={<Trash2 size={14} />} onClick={() => void deleteFile()}>Delete</Button>
                  </div>
                </div>
                {fileLoading ? <Loading /> : <CodeEditor value={content} onChange={setContent} height="calc(100vh - 360px)" />}
              </>
            ) : (
              <EmptyState icon={<Code2 size={28} />} title="Select a file to edit" description="YAML highlighting, syntax validation and automatic internal Git commits are included." />
            )}
          </Card>
        </div>
      )}
      {tab === "playbooks" && (
        <Card>
          <div className="card-heading"><div><h2>Registered playbooks</h2><p>Entrypoints available to job templates and direct runs.</p></div><Button size="sm" variant="primary" icon={<Plus size={14} />} onClick={() => setPlaybookOpen("new")}>Register playbook</Button></div>
          {playbooks.length === 0 ? <EmptyState icon={<Play size={26} />} title="No playbooks registered" description="Create a YAML playbook in the Files tab, then register it here." /> : (
            <div className="table-wrap">
              <table className="table">
                <thead><tr><th>Name</th><th>Entrypoint</th><th>Category</th><th>Defaults</th><th /></tr></thead>
                <tbody>
                  {playbooks.map((playbook) => (
                    <tr key={playbook.id}>
                      <td><strong>{playbook.name}</strong><div className="subtle">{playbook.description}</div></td>
                      <td><code>{playbook.entrypoint}</code></td>
                      <td><span className="category-pill">{playbook.category}</span></td>
                      <td><div className="subtle">{playbook.default_inventory_id || "No inventory"} · {playbook.default_environment_id || "No environment"}</div></td>
                      <td>
                        <div className="row-actions">
                          <Button size="sm" variant="ghost" icon={<ShieldCheck size={14} />} onClick={() => setSyntaxCheck(playbook)}>Syntax check</Button>
                          <button className="icon-btn" onClick={() => setPlaybookOpen(playbook)}><Pencil size={15} /></button>
                          <button className="icon-btn" onClick={() => setDeletePlaybook(playbook)}><Trash2 size={15} /></button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </Card>
      )}
      {tab === "history" && <ProjectHistory projectID={id} />}
      {tab === "settings" && <ProjectSettings project={project} onSaved={() => void load()} onDelete={() => setShowDelete(true)} />}
      {newFileOpen && (
        <CreateFileModal
          projectID={id}
          onClose={() => setNewFileOpen(false)}
          onCreated={async (path) => { setNewFileOpen(false); await load(); await selectFile(path); }}
        />
      )}
      {newDirOpen && <CreateDirModal projectID={id} onClose={() => setNewDirOpen(false)} onCreated={async () => { setNewDirOpen(false); await load(); }} />}
      {uploadOpen && <UploadFilesModal projectID={id} onClose={() => setUploadOpen(false)} onUploaded={async () => { setUploadOpen(false); await load(); }} />}
      {playbookOpen && (
        <PlaybookModal
          projectID={id}
          playbook={playbookOpen === "new" ? undefined : playbookOpen}
          files={files}
          onClose={() => setPlaybookOpen(null)}
          onSaved={async () => { setPlaybookOpen(null); await load(); }}
        />
      )}
      {deletePlaybook && (
        <ConfirmDialog
          open
          title={`Delete playbook “${deletePlaybook.name}”?`}
          message="Templates using this playbook must be removed first. The project file is not deleted."
          onCancel={() => setDeletePlaybook(null)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/playbooks/${deletePlaybook.id}`, { method: "DELETE" });
              toast.push("success", "Playbook registration deleted.");
              setDeletePlaybook(null);
              await load();
            } catch (e) {
              toast.push("error", errorMessage(e));
              setDeletePlaybook(null);
            }
          }}
        />
      )}
      {syntaxCheck && <SyntaxCheckModal playbook={syntaxCheck} onClose={() => setSyntaxCheck(null)} />}
      {requirementsOpen && (
        <RequirementsModal
          projectID={id}
          onClose={() => setRequirementsOpen(false)}
        />
      )}
      {showDelete && (
        <ConfirmDialog
          open
          title="Delete project?"
          message="The project directory and its internal Git history will be deleted. Jobs and templates must be removed first."
          busy={false}
          onCancel={() => setShowDelete(false)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/projects/${id}`, { method: "DELETE" });
              toast.push("success", "Project deleted.");
              navigate("/projects");
            } catch (e) {
              toast.push("error", errorMessage(e));
              setShowDelete(false);
            }
          }}
        />
      )}
    </div>
  );
}

function CreateFileModal({ projectID, onClose, onCreated }: { projectID: string; onClose: () => void; onCreated: (path: string) => void }) {
  const toast = useToast();
  const [path, setPath] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [uploadOpen, setUploadOpen] = useState(false);
  const submit = async () => {
    setBusy(true);
    try {
      await api(`/api/v1/projects/${projectID}/file`, { method: "PUT", body: { path, content: "" } });
      toast.push("success", "File created.");
      onCreated(path);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Modal open onClose={onClose} title="New file" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>Create file</Button></>}>
        <Field label="Path" required hint="Relative to the project root, e.g. playbooks/site.yml">
          <input className="input" autoFocus value={path} onChange={(e) => setPath(e.target.value)} />
        </Field>
        {error && <div className="form-error">{error}</div>}
        <Button size="sm" variant="ghost" onClick={() => setUploadOpen(true)}>Upload files instead</Button>
      </Modal>
      {uploadOpen && <UploadFilesModal projectID={projectID} onClose={() => setUploadOpen(false)} onUploaded={() => { setUploadOpen(false); onClose(); }} />}
    </>
  );
}

function CreateDirModal({ projectID, onClose, onCreated }: { projectID: string; onClose: () => void; onCreated: () => void }) {
  const [path, setPath] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <Modal open onClose={onClose} title="New folder" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        await api(`/api/v1/projects/${projectID}/directory`, { method: "POST", body: { path } });
        onCreated();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Create folder</Button></>}>
      <Field label="Folder path" required><input className="input" autoFocus value={path} onChange={(e) => setPath(e.target.value)} /></Field>
      {error && <div className="form-error">{error}</div>}
    </Modal>
  );
}

function UploadFilesModal({ projectID, onClose, onUploaded }: { projectID: string; onClose: () => void; onUploaded: () => void }) {
  const toast = useToast();
  const [dir, setDir] = useState("");
  const [files, setFiles] = useState<FileList | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  return (
    <Modal open onClose={onClose} title="Upload files" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} disabled={!files?.length} onClick={async () => {
      if (!files) return;
      setBusy(true);
      try {
        const form = new FormData();
        form.append("dir", dir);
        for (const file of Array.from(files)) form.append("files", file);
        await api(`/api/v1/projects/${projectID}/upload`, { method: "POST", body: form });
        toast.push("success", "Files uploaded and committed.");
        onUploaded();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Upload</Button></>}>
      <div className="form-grid">
        <Field label="Target directory" hint="Leave empty for the project root. Parent directories must exist."><input className="input" value={dir} onChange={(e) => setDir(e.target.value)} /></Field>
        <Field label="Files" required><input className="input" type="file" multiple onChange={(e) => setFiles(e.target.files)} /></Field>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function PlaybookModal({ projectID, playbook, files, onClose, onSaved }: { projectID: string; playbook?: Playbook; files: ProjectFile[]; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [inventories, setInventories] = useState<Inventory[]>([]);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [form, setForm] = useState({
    name: playbook?.name || "", entrypoint: playbook?.entrypoint || "", description: playbook?.description || "",
    category: playbook?.category || "General", default_inventory_id: playbook?.default_inventory_id || "", default_environment_id: playbook?.default_environment_id || ""
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const yamlFiles = files.filter((file) => !file.is_dir && /\.(ya?ml)$/i.test(file.name));

  useEffect(() => {
    Promise.all([api<Page<Inventory>>("/api/v1/inventories?page_size=200"), api<{ items: Environment[] }>("/api/v1/environments")])
      .then(([inventoryData, envData]) => { setInventories(inventoryData.items); setEnvironments(envData.items); })
      .catch(() => undefined);
  }, []);

  return (
    <Modal open onClose={onClose} title={playbook ? `Edit ${playbook.name}` : "Register playbook"} wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        if (playbook) await api(`/api/v1/playbooks/${playbook.id}`, { method: "PATCH", body: form });
        else await api(`/api/v1/projects/${projectID}/playbooks`, { method: "POST", body: form });
        toast.push("success", playbook ? "Playbook updated." : "Playbook registered.");
        onSaved();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>{playbook ? "Save" : "Register"}</Button></>}>
      <div className="form-grid">
        <div className="form-grid two">
          <Field label="Display name" required><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
          <Field label="Entrypoint" required>
            <select className="input" value={form.entrypoint} onChange={(e) => setForm({ ...form, entrypoint: e.target.value })}>
              <option value="">Choose a YAML file…</option>
              {yamlFiles.map((file) => <option key={file.path} value={file.path}>{file.path}</option>)}
            </select>
          </Field>
        </div>
        <Field label="Description"><textarea className="input" rows={2} value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></Field>
        <div className="form-grid three">
          <Field label="Category"><input className="input" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })} /></Field>
          <Field label="Default inventory">
            <select className="input" value={form.default_inventory_id} onChange={(e) => setForm({ ...form, default_inventory_id: e.target.value })}>
              <option value="">None</option>
              {inventories.map((inventory) => <option key={inventory.id} value={inventory.id}>{inventory.name}</option>)}
            </select>
          </Field>
          <Field label="Default environment">
            <select className="input" value={form.default_environment_id} onChange={(e) => setForm({ ...form, default_environment_id: e.target.value })}>
              <option value="">None</option>
              {environments.filter((environment) => environment.status === "ready").map((environment) => <option key={environment.id} value={environment.id}>{environment.name}</option>)}
            </select>
          </Field>
        </div>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function SyntaxCheckModal({ playbook, onClose }: { playbook: Playbook; onClose: () => void }) {
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [environmentID, setEnvironmentID] = useState("");
  const [busy, setBusy] = useState(false);
  const [result, setResult] = useState<{ ok: boolean; output: string } | null>(null);

  useEffect(() => {
    api<{ items: Environment[] }>("/api/v1/environments").then((response) => {
      const ready = response.items.filter((environment) => environment.status === "ready");
      setEnvironments(ready);
      if (ready[0]) setEnvironmentID(ready[0].id);
    });
  }, []);

  return (
    <Modal open onClose={onClose} title={`Syntax check — ${playbook.name}`} wide footer={<><Button variant="ghost" onClick={onClose}>Close</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        setResult(await api(`/api/v1/projects/${playbook.project_id}/syntax-check`, { method: "POST", body: { playbook_id: playbook.id, environment_id: environmentID } }));
      } catch (e) {
        setResult({ ok: false, output: errorMessage(e) });
      } finally {
        setBusy(false);
      }
    }}>Run syntax check</Button></>}>
      <Field label="Runtime environment">
        <select className="input" value={environmentID} onChange={(e) => setEnvironmentID(e.target.value)}>
          <option value="">Choose…</option>
          {environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name}</option>)}
        </select>
      </Field>
      {result && <pre className={`check-output ${result.ok ? "ok" : "bad"}`}>{result.output || "No output."}</pre>}
    </Modal>
  );
}

function RequirementsModal({ projectID, onClose }: { projectID: string; onClose: () => void }) {
  const toast = useToast();
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [environmentID, setEnvironmentID] = useState("");
  const [content, setContent] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    Promise.all([
      api<{ items: Environment[] }>("/api/v1/environments"),
      api<{ content: string }>(`/api/v1/projects/${projectID}/file?path=requirements.yml`)
    ]).then(([envData, file]) => {
      setEnvironments(envData.items.filter((environment) => environment.status === "ready"));
      if (envData.items[0]) setEnvironmentID(envData.items.find((environment) => environment.status === "ready")?.id || "");
      setContent(file.content);
    }).catch((e) => setError(errorMessage(e)));
  }, [projectID]);

  return (
    <Modal open onClose={onClose} title="Install requirements.yml" wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} disabled={!environmentID} onClick={async () => {
      setBusy(true);
      try {
        await api(`/api/v1/environments/${environmentID}/galaxy/requirements`, { method: "POST", body: { content } });
        toast.push("success", "Galaxy requirements installed.");
        onClose();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Install into environment</Button></>}>
      <div className="form-grid">
        <Field label="Target runtime environment" required>
          <select className="input" value={environmentID} onChange={(e) => setEnvironmentID(e.target.value)}>
            <option value="">Choose…</option>
            {environments.map((environment) => <option key={environment.id} value={environment.id}>{environment.name}</option>)}
          </select>
        </Field>
        <Field label="requirements.yml"><CodeEditor value={content} onChange={setContent} height="280px" /></Field>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function ProjectHistory({ projectID }: { projectID: string }) {
  const toast = useToast();
  const [commits, setCommits] = useState<GitCommit[]>([]);
  const [loading, setLoading] = useState(true);
  const [diff, setDiff] = useState<{ commit: GitCommit; diff: string } | null>(null);
  const [busy, setBusy] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await api<{ items: GitCommit[]; head: string; dirty: boolean }>(`/api/v1/projects/${projectID}/git/log`);
      setCommits(response.items);
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [projectID, toast]);

  useEffect(() => { void load(); }, [load]);

  const showDiff = async (commit: GitCommit) => {
    try {
      const response = await api<{ diff: string }>(`/api/v1/projects/${projectID}/git/diff?commit=${commit.hash}`);
      setDiff({ commit, diff: response.diff });
    } catch (e) {
      toast.push("error", errorMessage(e));
    }
  };

  const restore = async (commit: GitCommit) => {
    if (!window.confirm(`Restore project files from commit ${commit.short}? This creates a new commit.`)) return;
    setBusy(true);
    try {
      await api(`/api/v1/projects/${projectID}/git/restore`, { method: "POST", body: { commit: commit.hash } });
      toast.push("success", "Project restored from version.");
      setDiff(null);
      await load();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  if (loading) return <Loading />;
  return (
    <Card>
      <div className="card-heading"><div><h2>Internal version history</h2><p>Every file change is committed automatically.</p></div><Button size="sm" variant="ghost" icon={<RefreshCw size={14} />} onClick={() => void load()}>Refresh</Button></div>
      {commits.length === 0 ? <EmptyState icon={<History size={26} />} title="No commits yet" description="Editing project files creates commits automatically." /> : (
        <div className="commit-list">
          {commits.map((commit) => (
            <div key={commit.hash} className="commit-row">
              <span className="commit-dot" />
              <div className="commit-main">
                <strong>{commit.message}</strong>
                <span><code>{commit.short}</code> · {commit.author} · {formatDate(commit.when)}</span>
              </div>
              <div className="row-actions">
                <Button size="sm" variant="ghost" onClick={() => void showDiff(commit)}>Diff</Button>
                <Button size="sm" variant="ghost" loading={busy} onClick={() => void restore(commit)}>Restore</Button>
              </div>
            </div>
          ))}
        </div>
      )}
      {diff && (
        <Modal open onClose={() => setDiff(null)} title={`Commit ${diff.commit.short}`} wide footer={<><Button variant="ghost" onClick={() => setDiff(null)}>Close</Button><Button variant="secondary" loading={busy} onClick={() => void restore(diff.commit)}>Restore this version</Button></>}>
          <div className="commit-summary"><strong>{diff.commit.message}</strong><span>{diff.commit.author} · {formatDate(diff.commit.when)}</span></div>
          <pre className="diff-view">{diff.diff}</pre>
        </Modal>
      )}
    </Card>
  );
}

function ProjectSettings({ project, onSaved, onDelete }: { project: Project; onSaved: () => void; onDelete: () => void }) {
  const toast = useToast();
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [form, setForm] = useState({
    name: project.name, description: project.description, git_branch: project.git_branch,
    git_credential_id: project.git_credential_id || "", sync_cron: project.sync_cron, sync_enabled: project.sync_enabled
  });
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    api<{ items: Credential[] }>("/api/v1/credentials").then((response) => setCredentials(response.items.filter((credential) => ["git", "git_token", "ssh_key"].includes(credential.type))));
  }, []);

  return (
    <div className="detail-grid">
      <Card>
        <div className="card-heading"><div><h2>Project settings</h2><p>Names, branch and synchronisation.</p></div></div>
        <div className="form-grid">
          <div className="form-grid two">
            <Field label="Name" required><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></Field>
            <Field label="Description"><input className="input" value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} /></Field>
          </div>
          {project.source_type === "git" && (
            <>
              <div className="form-grid two">
                <Field label="Branch" required><input className="input" value={form.git_branch} onChange={(e) => setForm({ ...form, git_branch: e.target.value })} /></Field>
                <Field label="Git credential">
                  <select className="input" value={form.git_credential_id} onChange={(e) => setForm({ ...form, git_credential_id: e.target.value })}>
                    <option value="">None</option>
                    {credentials.map((credential) => <option key={credential.id} value={credential.id}>{credential.name}</option>)}
                  </select>
                </Field>
              </div>
              <div className="form-grid two">
                <Field label="Synchronisation cron" hint="Five-field cron expression. Empty disables scheduled sync."><input className="input" value={form.sync_cron} onChange={(e) => setForm({ ...form, sync_cron: e.target.value })} placeholder="0 * * * *" /></Field>
                <label className="checkbox-row self-end"><input type="checkbox" checked={form.sync_enabled} onChange={(e) => setForm({ ...form, sync_enabled: e.target.checked })} /><span>Enable scheduled synchronisation</span></label>
              </div>
            </>
          )}
          {error && <div className="form-error">{error}</div>}
          <Button variant="primary" loading={busy} onClick={async () => {
            setBusy(true);
            try {
              await api(`/api/v1/projects/${project.id}`, { method: "PATCH", body: form });
              toast.push("success", "Project settings saved.");
              onSaved();
            } catch (e) {
              setError(errorMessage(e));
            } finally {
              setBusy(false);
            }
          }}>Save settings</Button>
        </div>
      </Card>
      <Card>
        <h2>Source</h2>
        <dl className="detail-list">
          <div><dt>Type</dt><dd>{project.source_type}</dd></div>
          {project.source_type === "git" && <div><dt>URL</dt><dd className="break">{project.git_url}</dd></div>}
          <div><dt>Branch</dt><dd>{project.git_branch}</dd></div>
          <div><dt>Last sync</dt><dd>{formatDate(project.last_sync_at)}</dd></div>
          <div><dt>HEAD</dt><dd><code>{project.head?.slice(0, 12) || "—"}</code></dd></div>
        </dl>
        <div className="danger-zone">
          <h3>Danger zone</h3>
          <p>Deleting the project removes its files and internal Git repository. Job history stays intact.</p>
          <Button variant="danger" onClick={onDelete}>Delete project</Button>
        </div>
      </Card>
    </div>
  );
}
