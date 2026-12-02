import { useNavigate } from "react-router-dom";
import { ArrowUpRight, Ban } from "lucide-react";
import type { Job } from "../types";
import { formatDuration, formatRelative, StatusBadge } from "./ui";
import { useState } from "react";
import { api, errorMessage } from "../api";
import { useToast } from "./ui";

export function JobTable({ jobs, compact = false, onChanged }: { jobs: Job[]; compact?: boolean; onChanged?: () => void }) {
  const navigate = useNavigate();
  const toast = useToast();
  const [canceling, setCanceling] = useState<string>("");

  const cancel = async (job: Job, event: React.MouseEvent) => {
    event.stopPropagation();
    if (!window.confirm(`Cancel job "${job.name}"?`)) return;
    setCanceling(job.id);
    try {
      await api(`/api/v1/jobs/${job.id}/cancel`, { method: "POST" });
      toast.push("info", "Cancellation requested.");
      onChanged?.();
    } catch (e) {
      toast.push("error", errorMessage(e));
    } finally {
      setCanceling("");
    }
  };

  if (jobs.length === 0) return null;
  return (
    <div className="table-wrap">
      <table className="table job-table">
        <thead>
          <tr>
            <th>Status</th>
            <th>Job</th>
            {!compact && <th>Playbook</th>}
            {!compact && <th>Inventory</th>}
            <th>Started</th>
            <th>Duration</th>
            <th aria-label="Actions" />
          </tr>
        </thead>
        <tbody>
          {jobs.map((job) => (
            <tr key={job.id} onClick={() => navigate(`/jobs/${job.id}`)} className="clickable">
              <td><StatusBadge status={job.status} /></td>
              <td>
                <div className="job-name">{job.name}</div>
                <div className="subtle">{job.template_name ? `Template · ${job.template_name}` : job.kind === "direct" ? "Direct execution" : job.kind} · {formatRelative(job.created_at)}</div>
              </td>
              {!compact && <td><code className="inline-code">{job.playbook_entrypoint}</code></td>}
              {!compact && <td>{job.inventory_name || "—"}</td>}
              <td>{formatRelative(job.started_at || job.created_at)}</td>
              <td>{formatDuration(job.duration_seconds)}</td>
              <td>
                <div className="row-actions">
                  {job.can_cancel && (
                    <button className="icon-btn" title="Cancel job" onClick={(event) => void cancel(job, event)} disabled={canceling === job.id}>
                      <Ban size={15} />
                    </button>
                  )}
                  <ArrowUpRight size={16} className="row-open" />
                </div>
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
