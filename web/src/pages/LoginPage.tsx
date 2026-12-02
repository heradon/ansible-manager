import { useState } from "react";
import { useNavigate } from "react-router-dom";
import { ArrowRight, Leaf, ShieldCheck, TerminalSquare } from "lucide-react";
import { useAuth } from "../auth";
import { errorMessage } from "../api";
import { Button, Field } from "../components/ui";

export function LoginPage() {
  const { login, setupStatus } = useAuth();
  const navigate = useNavigate();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      await login(username, password);
      navigate("/", { replace: true });
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="login-shell">
      <div className="login-brand-panel">
        <div className="brand">
          <div className="brand-mark">A</div>
          <div className="brand-copy"><strong>Ansible Manager</strong><span>Powerful underneath. Simple on the surface.</span></div>
        </div>
        <div className="login-pitch">
          <h1>Automation that operators can actually use.</h1>
          <p>Curated playbooks, live execution output and a complete audit trail — without exposing raw Ansible.</p>
          <ul>
            <li><TerminalSquare size={17} /> Real Ansible Runner output, streamed live</li>
            <li><ShieldCheck size={17} /> Isolated runtimes and encrypted credentials</li>
            <li><Leaf size={17} /> Single binary, SQLite, no containers</li>
          </ul>
        </div>
        <div className="login-version">Version {setupStatus?.version || "unknown"}</div>
      </div>
      <div className="login-form-panel">
        <div className="login-card">
          <div className="eyebrow">Welcome back</div>
          <h2>Sign in</h2>
          <p className="muted">Use your local Ansible Manager account.</p>
          <Field label="Username">
            <input className="input" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="username" />
          </Field>
          <Field label="Password">
            <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="current-password" onKeyDown={(e) => e.key === "Enter" && void submit()} />
          </Field>
          {error && <div className="form-error">{error}</div>}
          <Button variant="primary" onClick={() => void submit()} loading={busy}>Sign in <ArrowRight size={16} /></Button>
          <div className="login-footer">Session cookies are HttpOnly and SameSite protected.</div>
        </div>
      </div>
    </div>
  );
}
