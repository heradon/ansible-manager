import { useCallback, useEffect, useState } from "react";
import { useNavigate } from "react-router-dom";
import { Database, Download, FileUp, Plus, Search, Server, Users } from "lucide-react";
import { api, downloadFile, errorMessage, qs } from "../api";
import type { Inventory, Page } from "../types";
import { Button, EmptyState, ErrorBanner, Field, formatDate, Loading, Modal, PageHeader, Pagination, useToast } from "../components/ui";

export function InventoriesPage() {
  const navigate = useNavigate();
  const toast = useToast();
  const [items, setItems] = useState<Inventory[]>([]);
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
      const response = await api<Page<Inventory>>(`/api/v1/inventories${qs({ page, page_size: pageSize, q: query })}`);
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

  return (
    <div className="page">
      <PageHeader
        title="Inventories"
        subtitle="Static Ansible inventories with a visual tree and a raw YAML editor that stay in sync."
        actions={<><Button variant="secondary" icon={<FileUp size={15} />} onClick={() => setImportOpen(true)}>Import</Button><Button variant="primary" icon={<Plus size={16} />} onClick={() => setCreateOpen(true)}>New inventory</Button></>}
      />
      <div className="filter-bar">
        <div className="input-with-icon"><Search size={16} /><input className="input" placeholder="Search inventories…" value={query} onChange={(e) => { setQuery(e.target.value); setPage(1); }} /></div>
      </div>
      {error ? <ErrorBanner message={error} onRetry={() => void load()} /> : loading && items.length === 0 ? <Loading /> : items.length === 0 ? (
        <EmptyState icon={<Database size={28} />} title="No inventories yet" description="Create a static inventory manually or import an existing INI/YAML file." action={<Button variant="primary" onClick={() => setCreateOpen(true)}>Create inventory</Button>} />
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead><tr><th>Name</th><th>Hosts</th><th>Groups</th><th>Updated</th><th /></tr></thead>
            <tbody>
              {items.map((inventory) => (
                <tr key={inventory.id} className="clickable" onClick={() => navigate(`/inventories/${inventory.id}`)}>
                  <td><strong>{inventory.name}</strong><div className="subtle">{inventory.description || "No description"}</div></td>
                  <td><span className="inline-stat"><Server size={14} />{inventory.host_count}</span></td>
                  <td><span className="inline-stat"><Users size={14} />{inventory.group_count}</span></td>
                  <td>{formatDate(inventory.updated_at)}</td>
                  <td>
                    <div className="row-actions">
                      <button className="icon-btn" title="Export YAML" onClick={(event) => { event.stopPropagation(); void downloadFile(`/api/v1/inventories/${inventory.id}/export?format=yaml`, `${inventory.name}.yml`); }}><Download size={15} /></button>
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {items.length > 0 && <Pagination page={page} pageSize={pageSize} total={total} onChange={setPage} />}
      {createOpen && <CreateInventoryModal onClose={() => setCreateOpen(false)} onCreated={(id) => { setCreateOpen(false); navigate(`/inventories/${id}`); }} />}
      {importOpen && <ImportInventoryModal onClose={() => setImportOpen(false)} onImported={(id) => { setImportOpen(false); navigate(`/inventories/${id}`); }} />}
    </div>
  );
}

function CreateInventoryModal({ onClose, onCreated }: { onClose: () => void; onCreated: (id: string) => void }) {
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const inventory = await api<Inventory>("/api/v1/inventories", {
        method: "POST",
        body: {
          name,
          description,
          format: "yaml",
          content: "all:\n  hosts:\n    localhost:\n      ansible_connection: local\n  children: {}\n  vars: {}\n"
        }
      });
      toast.push("success", "Inventory created.");
      onCreated(inventory.id);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="New inventory" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>Create inventory</Button></>}>
      <div className="form-grid">
        <Field label="Name" required><input className="input" autoFocus value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        <div className="info-box">A starter inventory with a localhost host will be created. You can edit it visually or as YAML.</div>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function ImportInventoryModal({ onClose, onImported }: { onClose: () => void; onImported: (id: string) => void }) {
  const toast = useToast();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [format, setFormat] = useState("auto");
  const [file, setFile] = useState<File | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const submit = async () => {
    if (!file) { setError("Choose an INI or YAML file."); return; }
    setBusy(true);
    setError("");
    try {
      const data = new FormData();
      data.append("name", name);
      data.append("description", description);
      if (format !== "auto") data.append("format", format);
      data.append("file", file);
      const inventory = await api<Inventory>("/api/v1/inventories/import", { method: "POST", body: data });
      toast.push("success", "Inventory imported.");
      onImported(inventory.id);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title="Import inventory" footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>Import</Button></>}>
      <div className="form-grid">
        <Field label="Name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="Description"><input className="input" value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        <Field label="Format">
          <select className="input" value={format} onChange={(e) => setFormat(e.target.value)}>
            <option value="auto">Detect from extension</option>
            <option value="yaml">YAML</option>
            <option value="ini">INI</option>
          </select>
        </Field>
        <Field label="File" required hint="Maximum 8 MB."><input className="input" type="file" accept=".yml,.yaml,.ini,text/yaml,text/plain" onChange={(e) => setFile(e.target.files?.[0] || null)} /></Field>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}
