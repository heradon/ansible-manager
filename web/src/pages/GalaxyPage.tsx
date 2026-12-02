import { useEffect, useState } from "react";
import { PackageSearch } from "lucide-react";
import { api, errorMessage } from "../api";
import type { Environment } from "../types";
import { EmptyState, ErrorBanner, Loading, PageHeader } from "../components/ui";
import { GalaxyPanel } from "../components/GalaxyPanel";

export function GalaxyPage() {
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [selected, setSelected] = useState("");
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");

  useEffect(() => {
    api<{ items: Environment[] }>("/api/v1/environments").then((response) => {
      const ready = response.items.filter((environment) => environment.status === "ready");
      setEnvironments(ready);
      if (ready[0]) setSelected(ready[0].id);
    }).catch((e) => setError(errorMessage(e))).finally(() => setLoading(false));
  }, []);

  if (loading) return <Loading />;
  if (error) return <ErrorBanner message={error} />;
  const environment = environments.find((item) => item.id === selected);
  return (
    <div className="page">
      <PageHeader title="Galaxy" subtitle="Roles, collections and requirements.yml — scoped to one isolated environment." />
      {environments.length === 0 ? (
        <EmptyState icon={<PackageSearch size={28} />} title="No ready environment" description="Create and validate an execution environment before managing Galaxy content." />
      ) : (
        <>
          <div className="filter-bar">
            <select className="input compact" value={selected} onChange={(event) => setSelected(event.target.value)}>
              {environments.map((item) => <option key={item.id} value={item.id}>{item.name} · Python {item.python_version} · Ansible {item.ansible_version}</option>)}
            </select>
          </div>
          {environment && <GalaxyPanel environment={environment} />}
        </>
      )}
    </div>
  );
}
