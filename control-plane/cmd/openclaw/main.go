package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}

	cmd := os.Args[1]
	switch cmd {
	case "health":
		doHealth()
	case "init":
		doInit()
	case "cleanup":
		doCleanup()
	case "agent":
		doAgent(os.Args[2:])
	case "policy":
		doPolicy(os.Args[2:])
	case "run":
		doRun(os.Args[2:])
	case "events":
		doEvents(os.Args[2:])
	default:
		usage()
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `openclaw CLI (MVP)

Commands:
  init                  create config dirs and copy example manifests/policies
  health                check control plane
  agent list            list agents
  agent inspect <id>    show agent details
  agent reload          reload manifests from disk
  policy list           list policies
  run create --agent <id>   create and start a run
  run inspect <run-id>     show run details
  run stop <run-id>        stop a run
  events list [--agent-id <id>] [--run-id <id>] [--format table|json]
  cleanup [--older-than-hours 24]   remove workspaces for terminal runs
`)
}

// checkResponse reads body and exits 1 on non-2xx.
func checkResponse(resp *http.Response, err error) []byte {
	if err != nil {
		fmt.Fprintf(os.Stderr, "request failed: %v\n", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		fmt.Fprintf(os.Stderr, "error %d: %s\n", resp.StatusCode, string(body))
		os.Exit(1)
	}
	return body
}

func apiBase() string {
	base := os.Getenv("OPENCLAW_API_ADDR")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	return base
}

func doHealth() {
	resp, err := http.Get(apiBase() + "/healthz")
	body := checkResponse(resp, err)
	os.Stdout.Write(body)
}

func doInit() {
	root := os.Getenv("OPENCLAW_ROOT")
	if root == "" {
		root = "."
	}
	agentsDir := filepath.Join(root, "config", "agents")
	policiesDir := filepath.Join(root, "config", "policies")
	examplesAgents := filepath.Join(root, "examples", "agents")
	examplesPolicies := filepath.Join(root, "examples", "policies")
	if err := os.MkdirAll(agentsDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", agentsDir, err)
		os.Exit(1)
	}
	if err := os.MkdirAll(policiesDir, 0755); err != nil {
		fmt.Fprintf(os.Stderr, "mkdir %s: %v\n", policiesDir, err)
		os.Exit(1)
	}
	copyYamlDir(examplesAgents, agentsDir)
	copyYamlDir(examplesPolicies, policiesDir)
	fmt.Printf("Config dirs: %s, %s\n", agentsDir, policiesDir)
	fmt.Println("Set OPENCLAW_AGENT_DIR and OPENCLAW_POLICY_DIR to these paths when running openclawd.")
}

func copyYamlDir(src, dst string) {
	entries, err := os.ReadDir(src)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		ext := filepath.Ext(e.Name())
		if ext != ".yaml" && ext != ".yml" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, e.Name()))
		if err != nil {
			continue
		}
		_ = os.WriteFile(filepath.Join(dst, e.Name()), data, 0644)
	}
}

func doAgent(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: agent list|inspect <id>|reload")
		os.Exit(1)
	}
	sub := args[0]
	switch sub {
	case "list":
		resp, err := http.Get(apiBase() + "/agents")
		body := checkResponse(resp, err)
		os.Stdout.Write(body)
	case "inspect":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: agent inspect <id>")
			os.Exit(1)
		}
		id := args[1]
		resp, err := http.Get(apiBase() + "/agents/" + id)
		body := checkResponse(resp, err)
		os.Stdout.Write(body)
		os.Stdout.Write([]byte("\n"))
	case "reload":
		req, _ := http.NewRequest(http.MethodPost, apiBase()+"/agents/reload", nil)
		resp, err := http.DefaultClient.Do(req)
		body := checkResponse(resp, err)
		os.Stdout.Write(body)
	default:
		fmt.Fprintln(os.Stderr, "unknown agent subcommand")
		os.Exit(1)
	}
}

func doPolicy(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: policy list|test")
		os.Exit(1)
	}
	switch args[0] {
	case "list":
		resp, err := http.Get(apiBase() + "/policies")
		body := checkResponse(resp, err)
		os.Stdout.Write(body)
	case "test":
		fmt.Fprintln(os.Stderr, "policy test is not implemented yet; this command is a stub")
	default:
		fmt.Fprintln(os.Stderr, "unknown policy subcommand")
		os.Exit(1)
	}
}

func doRun(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: run create|inspect|stop ...")
		os.Exit(1)
	}
	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("run create", flag.ExitOnError)
		agentID := fs.String("agent", "", "agent id")
		_ = fs.Parse(args[1:])
		if *agentID == "" {
			fmt.Fprintln(os.Stderr, "--agent is required")
			os.Exit(1)
		}
		body, _ := json.Marshal(map[string]string{"agent_id": *agentID})
		resp, err := http.Post(apiBase()+"/runs", "application/json", bytes.NewReader(body))
		out := checkResponse(resp, err)
		os.Stdout.Write(out)
		os.Stdout.Write([]byte("\n"))
	case "inspect":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: run inspect <run-id>")
			os.Exit(1)
		}
		id := args[1]
		resp, err := http.Get(apiBase() + "/runs/" + id)
		out := checkResponse(resp, err)
		os.Stdout.Write(out)
		os.Stdout.Write([]byte("\n"))
	case "stop":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "usage: run stop <run-id>")
			os.Exit(1)
		}
		id := args[1]
		req, _ := http.NewRequest(http.MethodPost, apiBase()+"/runs/"+id+"/stop", nil)
		resp, err := http.DefaultClient.Do(req)
		out := checkResponse(resp, err)
		os.Stdout.Write(out)
		os.Stdout.Write([]byte("\n"))
	default:
		fmt.Fprintln(os.Stderr, "unknown run subcommand")
		os.Exit(1)
	}
}

func doEvents(args []string) {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "usage: events list [--agent-id] [--run-id]")
		os.Exit(1)
	}
	if args[0] != "list" {
		fmt.Fprintln(os.Stderr, "unknown events subcommand")
		os.Exit(1)
	}
	fs := flag.NewFlagSet("events list", flag.ExitOnError)
	agentID := fs.String("agent-id", "", "agent id")
	runID := fs.String("run-id", "", "run id")
	format := fs.String("format", "table", "output format: table, json")
	_ = fs.Parse(args[1:])

	url := apiBase() + "/events"
	sep := "?"
	if *agentID != "" {
		url += sep + "agent_id=" + *agentID
		sep = "&"
	}
	if *runID != "" {
		url += sep + "run_id=" + *runID
	}

	resp, err := http.Get(url)
	body := checkResponse(resp, err)

	if *format == "json" {
		os.Stdout.Write(body)
		os.Stdout.Write([]byte("\n"))
		return
	}

	// Table format: human-readable audit log
	var events []struct {
		ID        string                 `json:"id"`
		Timestamp string                 `json:"timestamp"`
		Type      string                 `json:"type"`
		Severity  string                 `json:"severity"`
		Summary   string                 `json:"summary"`
		Source    string                 `json:"source"`
		Payload   map[string]interface{} `json:"payload,omitempty"`
	}
	if err := json.Unmarshal(body, &events); err != nil {
		os.Stdout.Write(body)
		os.Stdout.Write([]byte("\n"))
		return
	}

	fmt.Println("TIMESTAMP                    TYPE                    SEVERITY  SUMMARY")
	fmt.Println("------------------------------------------------------------------------")
	for _, e := range events {
		ts := e.Timestamp
		if len(ts) > 26 {
			ts = ts[:26]
		}
		fmt.Printf("%-27s %-23s %-8s  %s\n", ts, trunc(e.Type, 22), trunc(e.Severity, 7), trunc(e.Summary, 60))
	}
}

func doCleanup() {
	fs := flag.NewFlagSet("cleanup", flag.ExitOnError)
	olderThan := fs.Int("older-than-hours", 24, "only clean runs stopped longer than N hours ago")
	_ = fs.Parse(os.Args[2:])

	url := fmt.Sprintf("%s/cleanup?older_than_hours=%d", apiBase(), *olderThan)
	req, _ := http.NewRequest(http.MethodPost, url, nil)
	resp, err := http.DefaultClient.Do(req)
	body := checkResponse(resp, err)
	os.Stdout.Write(body)
	os.Stdout.Write([]byte("\n"))
}

func trunc(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-2] + ".."

