package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	t, ok := s.Tasks.Get(r.PathValue("id"))
	if !ok {
		notFound(w, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTaskEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	history, ch, done, ok := s.Tasks.Subscribe(id)
	if !ok {
		notFound(w, "task not found")
		return
	}
	defer s.Tasks.Unsubscribe(id, ch)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "sse_unsupported", "Streaming is not supported", nil)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\n\n")
	for _, ev := range history {
		data, _ := json.Marshal(ev)
		fmt.Fprintf(w, "id: %d\nevent: task\ndata: %s\n\n", ev.Seq, data)
	}
	flusher.Flush()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			t, _ := s.Tasks.Get(id)
			payload, _ := json.Marshal(map[string]any{"status": t.Status, "task": t})
			fmt.Fprintf(w, "event: done\ndata: %s\n\n", payload)
			flusher.Flush()
			return
		case ev, open := <-ch:
			if !open {
				return
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "id: %d\nevent: task\ndata: %s\n\n", ev.Seq, data)
			flusher.Flush()
		}
	}
}

var _ = strconv.Itoa
