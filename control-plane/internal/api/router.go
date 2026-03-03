package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/openclaw/control-plane/internal/agents"
	"github.com/openclaw/control-plane/internal/events"
	"github.com/openclaw/control-plane/internal/policy"
	"github.com/openclaw/control-plane/internal/runs"
	"github.com/openclaw/control-plane/internal/tools"
)

// Router wires HTTP routes to control-plane services.
func NewRouter(
	agentRegistry *agents.Registry,
	policyStore *policy.Store,
	runService *runs.Service,
	toolRegistry *tools.Registry,
	eventStore *events.Store,
	logger *log.Logger,
) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Agents collection.
	mux.HandleFunc("/agents", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list := agentRegistry.List()
			writeJSON(w, http.StatusOK, list)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// POST /agents/reload to reload manifests from disk.
	mux.HandleFunc("/agents/reload", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err := agentRegistry.Reload(r.Context()); err != nil {
			http.Error(w, "failed to reload agents: "+err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reloaded"})
	})

	// Agent detail: GET /agents/{id}
	mux.HandleFunc("/agents/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/agents/")
		if id == "" {
			http.NotFound(w, r)
			return
		}
		agent, ok := agentRegistry.Get(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, http.StatusOK, agent)
	})

	// Runs collection.
	mux.HandleFunc("/runs", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list := runService.List()
			writeJSON(w, http.StatusOK, list)
		case http.MethodPost:
			var req struct {
				AgentID string `json:"agent_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
			if req.AgentID == "" {
				http.Error(w, "agent_id is required", http.StatusBadRequest)
				return
			}
			run, err := runService.CreateRun(r.Context(), req.AgentID)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			writeJSON(w, http.StatusCreated, run)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// GET /tools — list registered tools (for policy and clients).
	mux.HandleFunc("/tools", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		writeJSON(w, http.StatusOK, toolRegistry.List())
	})

	// Runs detail, stop, and tool invoke.
	mux.HandleFunc("/runs/", func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/runs/")
		if id == "" {
			http.NotFound(w, r)
			return
		}
		// POST /runs/{id}/tools/invoke — controlled tool execution (policy-checked, logged).
		if r.Method == http.MethodPost && strings.HasSuffix(id, "/tools/invoke") {
			runID := strings.TrimSuffix(id, "/tools/invoke")
			runID = strings.TrimSuffix(runID, "/")
			if runID == "" {
				http.Error(w, "run id required", http.StatusBadRequest)
				return
			}
			var body struct {
				Tool   string                 `json:"tool"`
				Params map[string]interface{} `json:"params"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, "invalid JSON body", http.StatusBadRequest)
				return
			}
			if body.Tool == "" {
				http.Error(w, "tool name is required", http.StatusBadRequest)
				return
			}
			if body.Params == nil {
				body.Params = make(map[string]interface{})
			}
			result, err := runService.InvokeTool(r.Context(), runID, body.Tool, body.Params)
			if err != nil {
				switch {
				case err == runs.ErrRunNotFound:
					http.NotFound(w, r)
					return
				case err == runs.ErrToolNotFound:
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "tool_not_found"})
					return
				case err == runs.ErrToolDenied:
					writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error(), "code": "tool_denied"})
					return
				default:
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
					return
				}
			}
			writeJSON(w, http.StatusOK, result)
			return
		}
		switch r.Method {
		case http.MethodGet:
			run, ok := runService.Get(id)
			if !ok {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, http.StatusOK, run)
		case http.MethodPost:
			// Support /runs/{id}/stop
			if strings.HasSuffix(id, "/stop") {
				id = strings.TrimSuffix(id, "/stop")
				run, err := runService.StopRun(r.Context(), id)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				writeJSON(w, http.StatusOK, run)
				return
			}
			http.Error(w, "unsupported POST on /runs/{id}", http.StatusBadRequest)
		default:
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	// Policies.
	mux.HandleFunc("/policies", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		list := policyStore.List()
		writeJSON(w, http.StatusOK, list)
	})

	// POST /cleanup to remove workspaces for terminal runs older than N hours.
	mux.HandleFunc("/cleanup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		olderThanHours := 24
		if v := r.URL.Query().Get("older_than_hours"); v != "" {
			if n, err := fmt.Sscanf(v, "%d", &olderThanHours); n != 1 || err != nil || olderThanHours < 0 {
				http.Error(w, "invalid older_than_hours", http.StatusBadRequest)
				return
			}
		}
		cleaned, err := runService.CleanupStaleWorkspaces(r.Context(), time.Duration(olderThanHours)*time.Hour)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"cleaned": cleaned})
	})

	// Events listing with optional filters.
	mux.HandleFunc("/events", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		q := r.URL.Query()
		var agentIDPtr, runIDPtr *string
		if v := q.Get("agent_id"); v != "" {
			agentIDPtr = &v
		}
		if v := q.Get("run_id"); v != "" {
			runIDPtr = &v
		}
		eventsList, err := eventStore.List(r.Context(), agentIDPtr, runIDPtr, 200)
		if err != nil {
			http.Error(w, "failed to list events", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, eventsList)
	})

	return loggingMiddleware(logger, mux)
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func loggingMiddleware(logger *log.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Printf("%s %s", r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}


