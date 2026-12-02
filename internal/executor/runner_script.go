package executor

const runnerScript = `#!/usr/bin/env python3
"""Thin streaming bridge between ansible-runner and ansible-manager."""
import json
import os
import sys
import threading
import traceback

lock = threading.Lock()

def emit(obj):
    try:
        line = json.dumps(obj, default=str, ensure_ascii=False)
    except Exception:
        return
    with lock:
        try:
            sys.stdout.write(line + "\n")
            sys.stdout.flush()
        except BrokenPipeError:
            pass

def main():
    if len(sys.argv) != 2:
        print("usage: am_runner.py <config.json>", file=sys.stderr)
        return 2
    with open(sys.argv[1], "r", encoding="utf-8") as f:
        cfg = json.load(f)
    extravars = {}
    if cfg.get("extravars"):
        with open(cfg["extravars"], "r", encoding="utf-8") as f:
            extravars = json.load(f)
    def handler(event):
        emit(event)
    try:
        import ansible_runner
    except Exception as exc:
        print("cannot import ansible_runner: %s" % exc, file=sys.stderr)
        emit({"__am_runner_done": True, "status": "failed", "rc": 3})
        return 3
    kwargs = {
        "private_data_dir": cfg["private_data_dir"],
        "project_dir": cfg["project_dir"],
        "playbook": cfg["playbook"],
        "inventory": cfg["inventory"],
        "extravars": extravars,
        "event_handler": handler,
        "quiet": True,
        "rotate_artifacts": 5,
    }
    if cfg.get("limit"):
        kwargs["limit"] = cfg["limit"]
    try:
        result = ansible_runner.run(**kwargs)
        rc = result.rc if isinstance(result.rc, int) else 1
        emit({"__am_runner_done": True, "status": result.status, "rc": rc})
        return rc
    except Exception as exc:
        traceback.print_exc()
        emit({"__am_runner_done": True, "status": "failed", "rc": 4, "error": str(exc)})
        return 4

if __name__ == "__main__":
    sys.exit(main())
`
