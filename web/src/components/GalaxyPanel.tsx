import { useCallback, useEffect, useState } from "react";
import { Download, PackageSearch, RefreshCw, Search, ShieldCheck, Trash2, Upload } from "lucide-react";
import { api, downloadFile, errorMessage } from "../api";
import type { Environment, GalaxySearchResult, GalaxyUpdate, JobEventsResponse } from "../types";
import { Button, Card, ConfirmDialog, EmptyState, ErrorBanner, Field, formatDate, Loading, Modal, Spinner, StatusBadge, useToast } from "./ui";
import { CodeEditor } from "./CodeEditor";

export function GalaxyPanel({ environment }: { environment: Environment }) {
  const toast = useToast();
  const [roles, setRoles] = useState(environment.galaxy_roles);
  const [collections, setCollections] = useState(environment.galaxy_collections);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [kind, setKind] = useState<"collection" | "role">("collection");
  const [query, setQuery] = useState("");
  const [searching, setSearching] = useState(false);
  const [results, setResults] = useState<GalaxySearchResult[]>([]);
  const [installTarget, setInstallTarget] = useState<GalaxySearchResult | null>(null);
  const [removeTarget, setRemoveTarget] = useState<{ kind: string; name: string } | null>(null);
  const [requirementsOpen, setRequirementsOpen] = useState(false);
  const [updates, setUpdates] = useState<GalaxyUpdate[] | null>(null);
  const [checkingUpdates, setCheckingUpdates] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await api<{ roles: typeof roles; collections: typeof collections }>(`/api/v1/environments/${environment.id}/galaxy`);
      setRoles(response.roles);
      setCollections(response.collections);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [environment.id]);

  useEffect(() => { void load(); }, [load]);

  const search = async () => {
    if (!query.trim()) return;
    setSearching(true);
    try {
      const response = await api<{ items: GalaxySearchResult[] }>(`/api/v1/environments/${environment.id}/galaxy/search?kind=${kind}&q=${encodeURIComponent(query.trim())}`);
      setResults(response.items);
      if (response.items.length === 0) toast.push("info", "No matching Galaxy content found.");
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setSearching(false);
    }
  };

  const checkUpdates = async () => {
    setCheckingUpdates(true);
    try {
      const response = await api<{ galaxy: GalaxyUpdate[] }>(`/api/v1/environments/${environment.id}/updates`);
      setUpdates(response.galaxy || []);
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setCheckingUpdates(false);
    }
  };

  if (loading) return <Loading />;

  return (
    <div className="galaxy-layout">
      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      <Card>
        <div className="card-heading"><div><h2>Search Galaxy</h2><p>Collections and roles are installed into this environment only.</p></div><div className="row-actions"><Button size="sm" variant="ghost" icon={<Upload size={14} />} onClick={() => setRequirementsOpen(true)}>requirements.yml</Button><Button size="sm" variant="ghost" icon={<Download size={14} />} onClick={() => void downloadFile(`/api/v1/environments/${environment.id}/galaxy/requirements`, "requirements.yml")}>Generate</Button></div></div>
        <div className="filter-bar">
          <select className="input compact" value={kind} onChange={(e) => setKind(e.target.value as typeof kind)}>
            <option value="collection">Collections</option>
            <option value="role">Roles</option>
          </select>
          <div className="input-with-icon"><Search size={15} /><input className="input" placeholder={kind === "collection" ? "namespace.name or collection name…" : "role search…"} value={query} onChange={(e) => setQuery(e.target.value)} onKeyDown={(e) => e.key === "Enter" && void search()} /></div>
          <Button variant="secondary" loading={searching} onClick={() => void search()}>Search</Button>
        </div>
        {results.length > 0 && (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Name</th><th>Latest</th><th>Requires Ansible</th><th /></tr></thead>
              <tbody>
                {results.map((result) => {
                  const name = `${result.namespace}.${result.name}`;
                  return (
                    <tr key={`${result.type}-${name}`}>
                      <td><strong>{name}</strong><div className="subtle">{result.description}</div></td>
                      <td>{result.version || "—"}</td>
                      <td>{result.requires_ansible || "—"}</td>
                      <td><Button size="sm" variant="secondary" onClick={() => setInstallTarget(result)}>Install</Button></td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      <div className="detail-grid">
        <Card>
          <div className="card-heading"><div><h2>Installed collections</h2><p>{collections.length} packages</p></div><Button size="sm" variant="ghost" icon={<RefreshCw size={14} />} onClick={() => void load()}>Refresh</Button></div>
          {collections.length === 0 ? <div className="side-empty">No collections installed.</div> : collections.map((collection) => (
            <div key={collection.name} className="package-row">
              <PackageSearch size={15} />
              <div><strong>{collection.name}</strong><small>{collection.version || "unknown version"}</small></div>
              <button className="icon-btn" onClick={() => setRemoveTarget({ kind: "collection", name: collection.name })}><Trash2 size={15} /></button>
            </div>
          ))}
        </Card>
        <Card>
          <div className="card-heading"><div><h2>Installed roles</h2><p>{roles.length} roles</p></div></div>
          {roles.length === 0 ? <div className="side-empty">No roles installed.</div> : roles.map((role) => (
            <div key={role.name} className="package-row">
              <ShieldCheck size={15} />
              <div><strong>{role.name}</strong><small>{role.version || "unknown version"}</small></div>
              <button className="icon-btn" onClick={() => setRemoveTarget({ kind: "role", name: role.name })}><Trash2 size={15} /></button>
            </div>
          ))}
        </Card>
      </div>
      <Card>
        <div className="card-heading"><div><h2>Available updates</h2><p>Updates are never installed automatically; a rollback snapshot is created first.</p></div><Button size="sm" variant="secondary" loading={checkingUpdates} onClick={() => void checkUpdates()}>Check updates</Button></div>
        {updates === null ? <div className="side-empty">Run a check to query the configured Galaxy server.</div> : updates.length === 0 ? <div className="side-empty">All installed Galaxy content is up to date.</div> : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Name</th><th>Installed</th><th>Latest</th><th>Compatibility</th><th /></tr></thead>
              <tbody>
                {updates.map((update) => (
                  <tr key={update.name + update.kind}>
                    <td><strong>{update.name}</strong><div className="subtle">{update.kind}</div></td>
                    <td>{update.installed}</td>
                    <td>{update.latest}</td>
                    <td><StatusBadge status={update.compatible ? "successful" : "failed"} label={update.compatible ? "Compatible" : "Check Ansible version"} /></td>
                    <td><Button size="sm" variant="secondary" disabled={!update.compatible} onClick={() => setInstallTarget({ type: update.kind, namespace: update.name.split(".")[0], name: update.name.split(".").slice(1).join("."), version: update.latest })}>Update</Button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Card>
      {installTarget && <InstallGalaxyModal environment={environment} target={installTarget} onClose={() => setInstallTarget(null)} onInstalled={() => { setInstallTarget(null); void load(); }} />}
      {removeTarget && (
        <ConfirmDialog
          open
          title={`Remove ${removeTarget.name}?`}
          message="A dependency snapshot is created before removal, so this can be rolled back."
          onCancel={() => setRemoveTarget(null)}
          onConfirm={async () => {
            try {
              await api(`/api/v1/environments/${environment.id}/galaxy/remove`, { method: "POST", body: removeTarget });
              toast.push("success", "Galaxy content removed.");
              setRemoveTarget(null);
              void load();
            } catch (e) {
              toast.push("error", errorMessage(e));
              setRemoveTarget(null);
            }
          }}
        />
      )}
      {requirementsOpen && <RequirementsModal environment={environment} onClose={() => { setRequirementsOpen(false); void load(); }} />}
    </div>
  );
}

function InstallGalaxyModal({ environment, target, onClose, onInstalled }: { environment: Environment; target: GalaxySearchResult; onClose: () => void; onInstalled: () => void }) {
  const toast = useToast();
  const name = `${target.namespace}.${target.name}`;
  const [versions, setVersions] = useState<{ version: string; requires_ansible?: string }[]>([]);
  const [version, setVersion] = useState(target.version || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    api<{ items: { version: string; requires_ansible?: string }[] }>(`/api/v1/environments/${environment.id}/galaxy/versions?kind=${target.type}&namespace=${encodeURIComponent(target.namespace)}&name=${encodeURIComponent(target.name)}`)
      .then((response) => { setVersions(response.items); if (!version && response.items[0]) setVersion(response.items[0].version); })
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setLoading(false));
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const install = async () => {
    setBusy(true);
    try {
      await api(`/api/v1/environments/${environment.id}/galaxy/install`, { method: "POST", body: { kind: target.type, name, version } });
      toast.push("success", `${name} installed.`);
      onInstalled();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={`Install ${name}`} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void install()}>Install</Button></>}>
      <div className="form-grid">
        <div className="detail-list">
          <div><dt>Environment</dt><dd>{environment.name} · Ansible {environment.ansible_version}</dd></div>
          <div><dt>Type</dt><dd>{target.type}</dd></div>
        </div>
        {loading ? <Spinner /> : (
          <Field label="Version" hint="A snapshot is created before installation so you can roll back.">
            <select className="input" value={version} onChange={(e) => setVersion(e.target.value)}>
              <option value="">Latest</option>
              {versions.map((item) => <option key={item.version} value={item.version}>{item.version}{item.requires_ansible ? ` · requires Ansible ${item.requires_ansible}` : ""}</option>)}
            </select>
          </Field>
        )}
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function RequirementsModal({ environment, onClose }: { environment: Environment; onClose: () => void }) {
  const toast = useToast();
  const [content, setContent] = useState("collections:\n  - name: ansible.posix\n    version: \"1.5.4\"\nroles: []\n");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [output, setOutput] = useState("");

  return (
    <Modal open onClose={onClose} title="Install requirements.yml" wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        const response = await api<{ output?: string[] }>(`/api/v1/environments/${environment.id}/galaxy/requirements`, { method: "POST", body: { content } });
        setOutput((response.output || []).join("\n"));
        toast.push("success", "Galaxy requirements installed.");
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Install requirements</Button></>}>
      <div className="form-grid">
        <Field label="requirements.yml"><CodeEditor value={content} onChange={setContent} height="320px" /></Field>
        {error && <div className="form-error">{error}</div>}
        {output && <pre className="check-output ok">{output}</pre>}
      </div>
    </Modal>
  );
}
