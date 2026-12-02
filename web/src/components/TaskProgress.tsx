import { useEffect, useState } from "react";
import { CheckCircle2, Loader2, XCircle } from "lucide-react";
import { api } from "../api";
import type { Task, TaskEvent } from "../types";

export function TaskProgress({ taskId, initial, onDone }: { taskId: string; initial?: Task; onDone?: (task: Task) => void }) {
  const [task, setTask] = useState<Task | null>(initial || null);
  const [events, setEvents] = useState<TaskEvent[]>(initial?.events || []);
  const [error, setError] = useState("");

  useEffect(() => {
    let closed = false;
    const source = new EventSource(`/api/v1/tasks/${taskId}/events`);
    const poll = window.setInterval(async () => {
      try {
        const t = await api<Task>(`/api/v1/tasks/${taskId}`);
        setTask(t);
        if (t.status !== "running") {
          window.clearInterval(poll);
          if (!closed) onDone?.(t);
        }
      } catch {
        // Ignore polling errors while the SSE stream is active.
      }
    }, 2000);

    source.addEventListener("task", (event) => {
      const next = JSON.parse((event as MessageEvent).data) as TaskEvent;
      setEvents((current) => (current.some((entry) => entry.seq === next.seq) ? current : [...current, next]));
      setTask((current) => (current ? { ...current, step: next.message, progress: next.progress } : current));
    });
    source.addEventListener("done", (event) => {
      closed = true;
      window.clearInterval(poll);
      try {
        const payload = JSON.parse((event as MessageEvent).data) as { status: string; task: Task };
        setTask(payload.task);
        onDone?.(payload.task);
      } catch {
        // fall through to polling
      }
      source.close();
    });
    source.onerror = () => {
      setError("Live progress lost; polling for status.");
      source.close();
    };
    return () => {
      closed = true;
      window.clearInterval(poll);
      source.close();
    };
  }, [taskId, onDone]);

  const status = task?.status;
  return (
    <div className={`task-progress ${status || ""}`}>
      <div className="task-progress-head">
        <span className="task-spinner">
          {status === "success" ? <CheckCircle2 size={18} /> : status === "failed" ? <XCircle size={18} /> : <Loader2 size={18} className="spin" />}
        </span>
        <div>
          <strong>{task?.step || "Starting…"}</strong>
          <small>{task?.title || "Background task"}</small>
        </div>
      </div>
      {typeof task?.progress === "number" && task.progress >= 0 && (
        <div className="progress-bar"><span style={{ width: `${Math.min(100, task.progress)}%` }} /></div>
      )}
      {events.length > 0 && (
        <div className="task-log">
          {events.slice(-8).map((event) => (
            <div key={event.seq}>{event.message}</div>
          ))}
        </div>
      )}
      {error && <div className="task-hint">{error}</div>}
      {task?.error && <div className="form-error">{task.error}</div>}
    </div>
  );
}
