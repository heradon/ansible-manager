import { Navigate, Outlet, Route, Routes } from "react-router-dom";
import { useAuth } from "./auth";
import { Layout } from "./components/Layout";
import { LoginPage } from "./pages/LoginPage";
import { SetupPage } from "./pages/SetupPage";
import { DashboardPage } from "./pages/DashboardPage";
import { JobsPage } from "./pages/JobsPage";
import { JobDetailPage } from "./pages/JobDetailPage";
import { SchedulesPage } from "./pages/SchedulesPage";
import { TemplatesPage } from "./pages/TemplatesPage";
import { TemplateDetailPage } from "./pages/TemplateDetailPage";
import { InventoriesPage } from "./pages/InventoriesPage";
import { InventoryDetailPage } from "./pages/InventoryDetailPage";
import { ProjectsPage } from "./pages/ProjectsPage";
import { ProjectDetailPage } from "./pages/ProjectDetailPage";
import { EnvironmentsPage } from "./pages/EnvironmentsPage";
import { EnvironmentDetailPage } from "./pages/EnvironmentDetailPage";
import { GalaxyPage } from "./pages/GalaxyPage";
import { CredentialsPage } from "./pages/CredentialsPage";
import { UsersPage } from "./pages/UsersPage";
import { SettingsPage } from "./pages/SettingsPage";
import { Loading } from "./components/ui";

function AdminGate() {
  const { user } = useAuth();
  if (user?.role !== "admin") return <Navigate to="/" replace />;
  return <Outlet />;
}

export function App() {
  const { user, loading, setupStatus } = useAuth();

  if (loading) {
    return <div className="boot-screen"><div className="brand-mark large">A</div><Loading label="Connecting to Ansible Manager…" /></div>;
  }
  if (!setupStatus) {
    return <div className="boot-screen"><Loading label="Checking setup status…" /></div>;
  }
  if (setupStatus.needs_setup) {
    return (
      <Routes>
        <Route path="*" element={<SetupPage />} />
      </Routes>
    );
  }
  if (!user) {
    return (
      <Routes>
        <Route path="*" element={<LoginPage />} />
      </Routes>
    );
  }

  return (
    <Routes>
      <Route element={<Layout />}>
        <Route index element={<DashboardPage />} />
        <Route path="jobs" element={<JobsPage mode="jobs" />} />
        <Route path="jobs/:id" element={<JobDetailPage />} />
        <Route path="schedules" element={<SchedulesPage />} />
        <Route path="history" element={<JobsPage mode="history" />} />
        <Route path="templates/:id" element={<TemplateDetailPage />} />
        <Route element={<AdminGate />}>
          <Route path="templates" element={<TemplatesPage />} />
          <Route path="inventories" element={<InventoriesPage />} />
          <Route path="inventories/:id" element={<InventoryDetailPage />} />
          <Route path="projects" element={<ProjectsPage />} />
          <Route path="projects/:id" element={<ProjectDetailPage />} />
          <Route path="environments" element={<EnvironmentsPage />} />
          <Route path="environments/:id" element={<EnvironmentDetailPage />} />
          <Route path="galaxy" element={<GalaxyPage />} />
          <Route path="credentials" element={<CredentialsPage />} />
          <Route path="users" element={<UsersPage />} />
          <Route path="settings" element={<SettingsPage />} />
        </Route>
        <Route path="*" element={<Navigate to="/" replace />} />
      </Route>
    </Routes>
  );
}
