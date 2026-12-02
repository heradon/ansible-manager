import { useCallback, useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import { Activity, History, Play, RefreshCw, Search } from "lucide-react";
import { useAuth } from "../auth";
import { api, errorMessage, qs } from "../api";
import type { Job, Page } from "../types";
import { Button, EmptyState, ErrorBanner, Loading, PageHeader, Pagination } from "../components/ui";
import { JobTable } from "../components/JobTable";
import { DirectRunModal } from "../components/DirectRunModal";

export function JobsPage({ mode }: { mode: "jobs" | "history" }) {
  const { user } = useAuth();
  const [searchParams, setSearchParams] = useSearchParams();
  const [jobs, setJobs] = useState<Job[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [query, setQuery] = useState(searchParams.get("q") || "");
  const [status, setStatus] = useState(searchParams.get("status") || (mode === "jobs" ? "active" : "all"));
  const [directRun, setDirectRun] = useState(false);
  const templateID = searchParams.get("template") || "";
  const pageSize = 25;

  const load = useCallback(async (quiet = false) => {
    if (!quiet) setLoading(true);
    try {
      const statusParam = status === "active" ? "queued,starting,running" : status === "all" ? "" : status;
      const response = await api<Page<Job>>(`/api/v1/jobs${qs({ page, page_size: pageSize, q: query, status: statusParam, template_id: templateID })}`);
      setJobs(response.items);
      setTotal(response.total || 0);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [page, query, status, templateID]);

  useEffect(() => { void load(); }, [load]);

  useEffect(() => {
    const timer = window.setInterval(() => {
      if (mode === "jobs" || jobs.some((job) => ["running", "starting", "queued"].includes(job.status))) void load(true);
    }, 5000);
    return () => window.clearInterval(timer);
  }, [load, mode, jobs]);

  useEffect(() => {
    const next = new URLSearchParams(searchParams);
    if (status !== (mode === "jobs" ? "active" : "all")) next.set("status", status); else next.delete("status");
    if (query) next.set("q", query); else next.delete("q");
    setSearchParams(next, { replace: true });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [status, query]);

  const statusOptions = mode === "jobs"
    ? [["active", "Active (running & waiting)"], ["all", "All jobs"], ["running", "Running"], ["queued", "Queued"], ["starting", "Starting"]]
    : [["all", "All finished"], ["successful", "Successful"], ["failed", "Failed"], ["canceled", "Canceled"], ["timeout", "Timeout"], ["interrupted", "Interrupted"]];

  return (
    <div className="page">
      <PageHeader
        title={mode === "jobs" ? "Jobs" : "Execution history"}
        subtitle={mode === "jobs" ? "Live output and waiting work." : "Every execution, fully preserved and searchable."}
        actions={
          <>
            <Button variant="ghost" icon={<RefreshCw size={15} />} onClick={() => void load()} loading={loading}>Refresh</Button>
            {user?.role === "admin" && <Button variant="primary" icon={<Play size={15} />} onClick={() => setDirectRun(true)}>Direct run</Button>}
          </>
        }
      />
      <div className="filter-bar">
        <div className="input-with-icon">
          <Search size={16} />
          <input
            className="input"
            placeholder="Search by job name, ID or playbook…"
            value={query}
            onChange={(event) => { setQuery(event.target.value); setPage(1); }}
          />
        </div>
        <select className="input compact" value={status} onChange={(event) => { setStatus(event.target.value); setPage(1); }}>
          {statusOptions.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select>
      </div>
      {error ? <ErrorBanner message={error} onRetry={() => void load()} /> : loading && jobs.length === 0 ? <Loading /> : jobs.length === 0 ? (
        <EmptyState
          icon={mode === "jobs" ? <Activity size={28} /> : <History size={28} />}
          title={mode === "jobs" ? "No active or waiting jobs" : "No executions match these filters"}
          description={mode === "jobs" ? "Queued and running playbook executions will appear here." : "Try clearing the search or status filter."}
        />
      ) : (
        <>
          <JobTable jobs={jobs} onChanged={() => void load(true)} />
          <Pagination page={page} pageSize={pageSize} total={total} onChange={setPage} />
        </>
      )}
      {directRun && <DirectRunModal onClose={() => { setDirectRun(false); void load(); }} />}
    </div>
  );
}
