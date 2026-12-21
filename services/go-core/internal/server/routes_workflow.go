package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/dongruncoder/lecture-lens/go-core/internal/workflow"
)

func (s *Server) registerWorkflows() {
	if s.deps.Store == nil {
		return
	}
	e := workflow.New(s.deps.Store, s.deps.DeepSeek, s.deps.Vault, s.deps.Sandbox)
	s.mux.HandleFunc("POST /api/v1/workflows/exam-sprint", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var q workflow.Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&q); err != nil {
			workflowError(w, workflow.ErrInput)
			return
		}
		id, err := e.Start(r.Context(), q)
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, http.StatusAccepted, map[string]string{"run_id": id})
	}))
	s.mux.HandleFunc("GET /api/v1/workflows", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.deps.Store.DB().QueryContext(r.Context(), `SELECT id,status,course_id FROM workflow_runs WHERE course_id=? ORDER BY rowid DESC LIMIT 50`, r.URL.Query().Get("course_id"))
		if err != nil {
			workflowError(w, err)
			return
		}
		defer rows.Close()
		list := []map[string]string{}
		for rows.Next() {
			var id, status, course string
			if err = rows.Scan(&id, &status, &course); err != nil {
				workflowError(w, err)
				return
			}
			list = append(list, map[string]string{"run_id": id, "status": status, "course_id": course})
		}
		if err = rows.Err(); err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"runs": list})
	}))
	const root = "/api/v1/workflows/{runId}"
	s.mux.HandleFunc("GET "+root, s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		run, err := e.Get(r.Context(), r.PathValue("runId"))
		if err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 200, run)
	}))
	s.mux.HandleFunc("POST "+root+"/approve", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		var p workflow.Plan
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil && err != io.EOF {
			workflowError(w, workflow.ErrInput)
			return
		}
		id := r.PathValue("runId")
		if err := e.Approve(r.Context(), id, p); err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 202, map[string]string{"run_id": id})
	}))
	s.mux.HandleFunc("POST "+root+"/resume", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("runId")
		if err := e.Resume(r.Context(), id); err != nil {
			workflowError(w, err)
			return
		}
		writeJSON(w, 202, map[string]string{"run_id": id})
	}))
	s.mux.HandleFunc("GET "+root+"/stream", s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("runId")
		last, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		started := false
		send := func(name string, v any) bool {
			data, err := json.Marshal(v)
			if err != nil {
				return false
			}
			_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
			return err == nil && http.NewResponseController(w).Flush() == nil
		}
		for {
			run, err := e.Get(r.Context(), id)
			if err != nil {
				if !started {
					workflowError(w, err)
				} else {
					send("error", map[string]string{"run_id": id})
				}
				return
			}
			if !started {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Accel-Buffering", "no")
				if !send("meta", map[string]string{"run_id": id, "status": run.Status}) {
					return
				}
				started = true
			}
			for _, step := range run.Steps {
				if step.ID > last {
					fmt.Fprintf(w, "id: %d\n", step.ID)
					if !send("step", step) {
						return
					}
					last = step.ID
				}
			}
			if run.Status != "running" {
				send(run.Status, run)
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	}))
}

func workflowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, workflow.ErrState):
		writeError(w, 409, "workflow_state_conflict", "工作流状态已改变，请刷新后再操作。")
	case errors.Is(err, workflow.ErrInput):
		writeError(w, 400, "invalid_workflow", "请检查考点、天数、题型权重与预算。")
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, 404, "workflow_not_found", "未找到工作流。")
	default:
		writeRepoError(w, err)
	}
}
