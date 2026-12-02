import { useCallback, useEffect, useState } from "react";
import { KeyRound, Plus, ShieldCheck, Trash2, Pencil, Settings2 } from "lucide-react";
import { api, errorMessage } from "../api";
import type { Credential, CredentialField, CredentialType } from "../types";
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
  useToast
} from "../components/ui";

type Tab = "credentials" | "types";

export function CredentialsPage() {
  const toast = useToast();
  const [tab, setTab] = useState<Tab>("credentials");
  const [credentials, setCredentials] = useState<Credential[]>([]);
  const [types, setTypes] = useState<CredentialType[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [editing, setEditing] = useState<Credential | "new" | null>(null);
  const [typeEditing, setTypeEditing] = useState<CredentialType | "new" | null>(null);
  const [deleteCredential, setDeleteCredential] = useState<Credential | null>(null);
  const [deleteType, setDeleteType] = useState<CredentialType | null>(null);

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const [credentialResponse, typeResponse] = await Promise.all([
        api<{ items: Credential[] }>("/api/v1/credentials"),
        api<{ items: CredentialType[] }>("/api/v1/credential-types")
      ]);
      setCredentials(credentialResponse.items);
      setTypes(typeResponse.items);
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
        title="Credentials"
        subtitle="AES-256-GCM encrypted secrets. Decrypted values are never returned to the browser."
        actions={
          tab === "credentials"
            ? <Button variant="primary" icon={<Plus size={16} />} onClick={() => setEditing("new")}>New credential</Button>
            : <Button variant="primary" icon={<Plus size={16} />} onClick={() => setTypeEditing("new")}>Custom type</Button>
        }
      />
      {error && <ErrorBanner message={error} onRetry={() => void load()} />}
      <div className="tabs">
        <button className={tab === "credentials" ? "active" : ""} onClick={() => setTab("credentials")}><KeyRound size={15} /> Credentials <span className="tab-count">{credentials.length}</span></button>
        <button className={tab === "types" ? "active" : ""} onClick={() => setTab("types")}><Settings2 size={15} /> Types <span className="tab-count">{types.length}</span></button>
      </div>
      {tab === "credentials" && (
        credentials.length === 0 ? <EmptyState icon={<KeyRound size={28} />} title="No credentials" description="Store SSH keys, passwords, Vault secrets, Git tokens and custom credential types." action={<Button variant="primary" onClick={() => setEditing("new")}>Create credential</Button>} /> : (
          <Card>
            <div className="table-wrap">
              <table className="table">
                <thead><tr><th>Name</th><th>Type</th><th>Assignment</th><th>Updated</th><th /></tr></thead>
                <tbody>
                  {credentials.map((credential) => (
                    <tr key={credential.id}>
                      <td><strong>{credential.name}</strong><div className="subtle">{credential.description}</div></td>
                      <td><span className="category-pill">{credential.type_name}</span><div className="secret-flags">{Object.entries(credential.configured).filter(([, value]) => value).slice(0, 3).map(([key]) => <em key={key}>{key} ✓</em>)}</div></td>
                      <td>{credential.usage > 0 ? `${credential.usage} inventory assignment(s)` : <span className="subtle">Not assigned</span>}</td>
                      <td>{formatDate(credential.updated_at)}</td>
                      <td><div className="row-actions"><button className="icon-btn" onClick={() => setEditing(credential)}><Pencil size={15} /></button><button className="icon-btn" onClick={() => setDeleteCredential(credential)}><Trash2 size={15} /></button></div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          </Card>
        )
      )}
      {tab === "types" && (
        <div className="type-grid">
          {types.map((type) => (
            <Card key={type.id} className="credential-type-card">
              <div className="card-heading"><div><h2>{type.name}</h2><p>{type.builtin ? "Built-in type" : "Custom type"}</p></div>{!type.builtin && <div className="row-actions"><button className="icon-btn" onClick={() => setTypeEditing(type)}><Pencil size={15} /></button><button className="icon-btn" onClick={() => setDeleteType(type)}><Trash2 size={15} /></button></div>}</div>
              <p className="muted">{type.description}</p>
              <div className="field-chips">{type.fields.map((field) => <span key={field.key} className="chip">{field.label}{field.required ? " *" : ""}</span>)}</div>
              <div className="subtle">{type.usage || 0} credential(s)</div>
            </Card>
          ))}
        </div>
      )}
      {editing && <CredentialModal credential={editing === "new" ? undefined : editing} types={types} onClose={() => setEditing(null)} onSaved={() => { setEditing(null); void load(); }} />}
      {typeEditing && <CredentialTypeModal type={typeEditing === "new" ? undefined : typeEditing} onClose={() => setTypeEditing(null)} onSaved={() => { setTypeEditing(null); void load(); }} />}
      {deleteCredential && (
        <ConfirmDialog open title={`Delete credential “${deleteCredential.name}”?`} message="Templates referencing this credential must be updated first. Inventory assignments are removed automatically." onCancel={() => setDeleteCredential(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/credentials/${deleteCredential.id}`, { method: "DELETE" });
            toast.push("success", "Credential deleted.");
            setDeleteCredential(null);
            void load();
          } catch (e) {
            toast.push("error", errorMessage(e));
            setDeleteCredential(null);
          }
        }} />
      )}
      {deleteType && (
        <ConfirmDialog open title={`Delete type “${deleteType.name}”?`} message="Only unused custom types can be deleted." onCancel={() => setDeleteType(null)} onConfirm={async () => {
          try {
            await api(`/api/v1/credential-types/${deleteType.id}`, { method: "DELETE" });
            toast.push("success", "Credential type deleted.");
            setDeleteType(null);
            void load();
          } catch (e) {
            toast.push("error", errorMessage(e));
            setDeleteType(null);
          }
        }} />
      )}
    </div>
  );
}

function CredentialModal({ credential, types, onClose, onSaved }: { credential?: Credential; types: CredentialType[]; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [typeID, setTypeID] = useState(credential?.type || types[0]?.id || "");
  const [name, setName] = useState(credential?.name || "");
  const [description, setDescription] = useState(credential?.description || "");
  const [values, setValues] = useState<Record<string, unknown>>(credential?.public_data || {});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const type = types.find((item) => item.id === typeID);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const data: Record<string, unknown> = {};
      for (const field of type?.fields || []) {
        const value = values[field.key];
        if (value !== undefined && value !== "") data[field.key] = value;
      }
      if (credential) {
        await api(`/api/v1/credentials/${credential.id}`, { method: "PATCH", body: { name, description, data } });
      } else {
        await api("/api/v1/credentials", { method: "POST", body: { name, description, type: typeID, data } });
      }
      toast.push("success", credential ? "Credential updated." : "Credential encrypted and stored.");
      onSaved();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={credential ? `Edit ${credential.name}` : "New credential"} footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={() => void submit()}>{credential ? "Save credential" : "Store credential"}</Button></>}>
      <div className="form-grid">
        <div className="form-grid two">
          <Field label="Name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
          <Field label="Type" required>
            <select className="input" value={typeID} disabled={Boolean(credential)} onChange={(e) => { setTypeID(e.target.value); setValues({}); }}>
              {types.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
            </select>
          </Field>
        </div>
        <Field label="Description"><input className="input" value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        {type?.fields.map((field) => (
          <CredentialFieldInput
            key={field.key}
            field={field}
            value={values[field.key]}
            configured={credential?.configured[field.key]}
            onChange={(value) => setValues((current) => ({ ...current, [field.key]: value }))}
          />
        ))}
        <div className="info-box small"><ShieldCheck size={15} /> Secrets are encrypted before leaving the request handler. Existing secrets stay unchanged when the field is left blank.</div>
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}

function CredentialFieldInput({ field, value, configured, onChange }: { field: CredentialField; value: unknown; configured?: boolean; onChange: (value: unknown) => void }) {
  const placeholder = configured ? "•••••••• (unchanged)" : field.help || "";
  if (field.type === "checkbox") {
    return <label className="checkbox-row"><input type="checkbox" checked={Boolean(value)} onChange={(e) => onChange(e.target.checked)} /><span>{field.label}</span></label>;
  }
  if (field.type === "select") {
    return <Field label={field.label} required={field.required} hint={field.help}><select className="input" value={String(value ?? "")} onChange={(e) => onChange(e.target.value)}><option value="">Choose…</option>{field.options?.map((option) => <option key={option}>{option}</option>)}</select></Field>;
  }
  if (field.type === "textarea") {
    return <Field label={field.label} required={field.required} hint={field.help}><textarea className="input mono" rows={7} value={String(value ?? "")} placeholder={placeholder} onChange={(e) => onChange(e.target.value)} /></Field>;
  }
  return <Field label={field.label} required={field.required} hint={field.help}><input className="input" type={field.type === "password" ? "password" : field.type === "number" ? "number" : "text"} value={String(value ?? "")} placeholder={placeholder} onChange={(e) => onChange(field.type === "number" ? Number(e.target.value) : e.target.value)} autoComplete="new-password" /></Field>;
}

function CredentialTypeModal({ type, onClose, onSaved }: { type?: CredentialType; onClose: () => void; onSaved: () => void }) {
  const toast = useToast();
  const [id, setID] = useState(type?.id || "");
  const [name, setName] = useState(type?.name || "");
  const [description, setDescription] = useState(type?.description || "");
  const [fields, setFields] = useState<CredentialField[]>(type?.fields || [{ key: "", label: "", type: "password", required: true, purpose: "extra_var", extra_var: "" }]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const update = (index: number, patch: Partial<CredentialField>) => setFields((current) => current.map((field, i) => i === index ? { ...field, ...patch } : field));

  return (
    <Modal open onClose={onClose} title={type ? `Edit ${type.name}` : "New custom credential type"} wide footer={<><Button variant="ghost" onClick={onClose}>Cancel</Button><Button variant="primary" loading={busy} onClick={async () => {
      setBusy(true);
      try {
        if (type) await api(`/api/v1/credential-types/${type.id}`, { method: "PATCH", body: { name, description, fields } });
        else await api("/api/v1/credential-types", { method: "POST", body: { id, name, description, fields } });
        toast.push("success", "Credential type saved.");
        onSaved();
      } catch (e) {
        setError(errorMessage(e));
      } finally {
        setBusy(false);
      }
    }}>Save type</Button></>}>
      <div className="form-grid">
        <div className="form-grid two">
          <Field label="Type ID" required hint="Lowercase letters, digits, underscores. Cannot be changed later."><input className="input" value={id} disabled={Boolean(type)} onChange={(e) => setID(e.target.value)} /></Field>
          <Field label="Display name" required><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></Field>
        </div>
        <Field label="Description"><input className="input" value={description} onChange={(e) => setDescription(e.target.value)} /></Field>
        <div className="form-section-heading"><div><h3>Fields</h3><p>Map fields to environment variables or extra variables.</p></div><Button size="sm" variant="secondary" icon={<Plus size={14} />} onClick={() => setFields((current) => [...current, { key: "", label: "", type: "password", required: true, purpose: "extra_var", extra_var: "" }])}>Add field</Button></div>
        {fields.map((field, index) => (
          <div className="param-editor" key={index}>
            <div className="form-grid three">
              <Field label="Key"><input className="input" value={field.key} onChange={(e) => update(index, { key: e.target.value })} /></Field>
              <Field label="Label"><input className="input" value={field.label} onChange={(e) => update(index, { label: e.target.value })} /></Field>
              <Field label="Input type"><select className="input" value={field.type} onChange={(e) => update(index, { type: e.target.value as CredentialField["type"] })}>{["text", "password", "textarea", "number", "checkbox"].map((t) => <option key={t}>{t}</option>)}</select></Field>
            </div>
            <div className="form-grid three">
              <Field label="Purpose"><select className="input" value={field.purpose || ""} onChange={(e) => update(index, { purpose: e.target.value })}><option value="">Extra variable (key)</option><option value="env">Environment variable</option><option value="extra_var">Extra variable</option></select></Field>
              {field.purpose === "env" && <Field label="ENV name"><input className="input" value={field.env_var || ""} onChange={(e) => update(index, { env_var: e.target.value })} placeholder="API_TOKEN" /></Field>}
              {field.purpose === "extra_var" && <Field label="Extra variable"><input className="input" value={field.extra_var || ""} onChange={(e) => update(index, { extra_var: e.target.value })} placeholder="api_token" /></Field>}
              <label className="checkbox-row self-end"><input type="checkbox" checked={field.required} onChange={(e) => update(index, { required: e.target.checked })} /><span>Required</span></label>
            </div>
            <Button size="sm" variant="ghost" icon={<Trash2 size={14} />} onClick={() => setFields((current) => current.filter((_, i) => i !== index))}>Remove field</Button>
          </div>
        ))}
        {error && <div className="form-error">{error}</div>}
      </div>
    </Modal>
  );
}
