package tools

// Tool defines a named tool with a structured input contract.
// Policy controls allow/deny via tools.allowed; all tools are deny-by-default.
type Tool struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	InputSchema map[string]string `json:"input_schema,omitempty"` // e.g. {"path": "string", "encoding": "optional string"}
}

// Registry holds the set of defined tools.
type Registry struct {
	tools map[string]Tool
}

// NewRegistry returns a registry with the default tool set.
func NewRegistry() *Registry {
	r := &Registry{tools: make(map[string]Tool)}
	for _, t := range defaultTools() {
		r.tools[t.Name] = t
	}
	return r
}

func defaultTools() []Tool {
	return []Tool{
		{
			Name:        "filesystem.read_file",
			Description: "Read contents of a file in the run workspace. Path must be relative to workspace.",
			InputSchema: map[string]string{"path": "required string"},
		},
		{
			Name:        "filesystem.write_file",
			Description: "Write content to a file in the run workspace. Path must be relative to workspace.",
			InputSchema: map[string]string{"path": "required string", "content": "required string"},
		},
		{
			Name:        "filesystem.delete_file",
			Description: "Delete a file or empty directory in the run workspace. Path must be relative to workspace.",
			InputSchema: map[string]string{"path": "required string"},
		},
		{
			Name:        "process.exec",
			Description: "Execute a program in the run environment (same workspace and chroot).",
			InputSchema: map[string]string{"argv": "required array of strings"},
		},
		{
			Name:        "shell.exec",
			Description: "Execute a shell command. Denied by default; must be explicitly allowed in policy.",
			InputSchema: map[string]string{"command": "required string"},
		},
	}
}

// Get returns the tool by name if defined.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// List returns all registered tools.
func (r *Registry) List() []Tool {
	out := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		out = append(out, t)
	}
	return out
}

// Exists returns true if the tool is registered.
func (r *Registry) Exists(name string) bool {
	_, ok := r.tools[name]
	return ok
}
