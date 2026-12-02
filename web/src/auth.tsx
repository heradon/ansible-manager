import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode
} from "react";
import { api, setCSRF } from "./api";
import type { SetupStatus, User } from "./types";

interface AuthContextValue {
  user: User | null;
  loading: boolean;
  setupStatus: SetupStatus | null;
  refresh: () => Promise<void>;
  refreshSetup: () => Promise<SetupStatus>;
  login: (username: string, password: string) => Promise<void>;
  acceptSession: (user: User, csrfToken: string) => void;
  logout: () => Promise<void>;
  theme: "light" | "dark";
  toggleTheme: () => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [user, setUser] = useState<User | null>(null);
  const [loading, setLoading] = useState(true);
  const [setupStatus, setSetupStatus] = useState<SetupStatus | null>(null);
  const [theme, setTheme] = useState<"light" | "dark">(() => {
    const stored = localStorage.getItem("am-theme");
    if (stored === "light" || stored === "dark") return stored;
    return window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  });

  useEffect(() => {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("am-theme", theme);
  }, [theme]);

  const refresh = useCallback(async () => {
    try {
      const status = await api<SetupStatus>("/api/v1/setup/status");
      setSetupStatus(status);
      if (status.needs_setup) {
        setUser(null);
        setCSRF("");
        return;
      }
      const me = await api<{ user: User; csrf_token: string }>("/api/v1/auth/me");
      setUser({ ...me.user, csrf_token: me.csrf_token });
      setCSRF(me.csrf_token);
    } catch {
      setUser(null);
      setCSRF("");
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  useEffect(() => {
    const onUnauthorized = () => {
      setUser(null);
      setCSRF("");
    };
    window.addEventListener("am:unauthorized", onUnauthorized);
    return () => window.removeEventListener("am:unauthorized", onUnauthorized);
  }, []);

  const login = useCallback(async (username: string, password: string) => {
    const response = await api<{ user: User; csrf_token: string }>("/api/v1/auth/login", {
      method: "POST",
      body: { username, password }
    });
    setUser({ ...response.user, csrf_token: response.csrf_token });
    setCSRF(response.csrf_token);
  }, []);

  const acceptSession = useCallback((nextUser: User, csrfToken: string) => {
    setUser({ ...nextUser, csrf_token: csrfToken });
    setCSRF(csrfToken);
    setSetupStatus((s) => (s ? { ...s, needs_setup: false } : s));
  }, []);

  const logout = useCallback(async () => {
    try {
      await api("/api/v1/auth/logout", { method: "POST" });
    } finally {
      setUser(null);
      setCSRF("");
    }
  }, []);

  const refreshSetup = useCallback(async () => {
    const status = await api<SetupStatus>("/api/v1/setup/status");
    setSetupStatus(status);
    return status;
  }, []);

  const toggleTheme = useCallback(() => {
    setTheme((value) => (value === "dark" ? "light" : "dark"));
  }, []);

  const value = useMemo(
    () => ({ user, loading, setupStatus, refresh, refreshSetup, login, acceptSession, logout, theme, toggleTheme }),
    [user, loading, setupStatus, refresh, refreshSetup, login, acceptSession, logout, theme, toggleTheme]
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const ctx = useContext(AuthContext);
  if (!ctx) throw new Error("useAuth must be used within AuthProvider");
  return ctx;
}
