package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/contract/wire"
)

// MCPTool describes a callable MCP tool and its public input schema.
type MCPTool struct {
	Name        string                                                          `json:"name"`
	Description string                                                          `json:"description"`
	InputSchema map[string]any                                                  `json:"inputSchema"`
	Authorize   func(ctx context.Context) error                                 `json:"-"`
	Call        func(ctx context.Context, rawArgs json.RawMessage) (any, error) `json:"-"`
}

// WithAuthorize attaches a per-tool authorization check executed before Call.
func (t MCPTool) WithAuthorize(fn func(context.Context) error) MCPTool {
	t.Authorize = fn
	return t
}

// MCPResource describes a readable URI or URI template.
type MCPResource struct {
	URITemplate string                                                `json:"uri"`
	Name        string                                                `json:"name"`
	Description string                                                `json:"description"`
	MimeType    string                                                `json:"mimeType"`
	Authorize   func(ctx context.Context) error                       `json:"-"`
	Read        func(ctx context.Context, uri string) (string, error) `json:"-"`
}

// NewTypedMCPTool binds a struct input and output to an MCP tool.
func NewTypedMCPTool[In, Out any](name, description string, fn func(context.Context, In) (Out, error)) MCPTool {
	rule, err := wire.ParseTagRule(reflect.TypeFor[In](), "", "", "")
	if err != nil || rule.Fields == nil {
		panic("httpserver: invalid MCP tool input contract")
	}
	return MCPTool{
		Name: name, Description: description, InputSchema: mcpSchema(rule),
		Call: func(ctx context.Context, args json.RawMessage) (any, error) {
			// Check presence, nullability, duplicate and unknown keys before binding.
			if _, err := wire.DecodeFields(args, rule.Fields); err != nil {
				return nil, err
			}
			var in In
			if err := json.Unmarshal(args, &in); err != nil {
				return nil, apperr.InvalidArgument("invalid arguments")
			}
			if err := wire.ValidateStruct(in); err != nil {
				return nil, err
			}
			out, err := fn(ctx, in)
			if err != nil {
				return nil, err
			}
			if err := wire.ValidateOutput(out); err != nil {
				return nil, err
			}
			return out, nil
		},
	}
}

func mcpSchema(r wire.Rule) map[string]any {
	s := map[string]any{}
	switch {
	case r.Fields != nil:
		props := map[string]any{}
		required := []string{}
		for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
			f := r.Fields[k]
			props[k] = mcpSchema(f)
			if !f.Optional {
				required = append(required, k)
			}
		}
		s["type"] = "object"
		s["properties"] = props
		s["required"] = required
		s["additionalProperties"] = false
	case r.Items != nil:
		s["type"] = "array"
		s["items"] = mcpSchema(*r.Items)
		s["minItems"] = r.MinItems
		s["maxItems"] = r.MaxItems
	case r.StringMapBytes != 0:
		s["type"] = "object"
		s["additionalProperties"] = map[string]string{"type": "string"}
	case r.Type == "string":
		s["type"] = "string"
		if r.Format == "uuid" {
			s["format"] = "uuid"
		} else if r.Format == "utc" {
			s["format"] = "date-time"
		}
		if !r.AllowEmpty {
			s["minLength"] = max(1, r.MinLength)
		}
		if r.MaxLength > 0 {
			s["maxLength"] = r.MaxLength
		}
		if r.Enum != nil {
			s["enum"] = r.Enum
		}
	case r.Type == "bool":
		s["type"] = "boolean"
	case r.IsTypedScalar():
		s["type"] = "integer"
		if r.Type == "float64" {
			s["type"] = "number"
		}
		if r.Min != "" {
			s["minimum"] = json.Number(r.Min)
		}
		if r.Max != "" {
			s["maximum"] = json.Number(r.Max)
		}
	}
	if r.Nullable {
		return map[string]any{"anyOf": []any{s, map[string]string{"type": "null"}}}
	}
	return s
}

// NewMCPHandler serves the POST request/response subset of MCP over HTTP.
// URI template variables match one nonempty segment.
func NewMCPHandler(log *slog.Logger, serverName, version string, inTools []MCPTool, inResources []MCPResource) http.Handler {
	tools := make([]MCPTool, len(inTools))
	copy(tools, inTools)
	resources := make([]MCPResource, len(inResources))
	copy(resources, inResources)
	variable := regexp.MustCompile(`\\\{[a-zA-Z0-9_]+\\\}`)
	patterns := make([]*regexp.Regexp, len(resources))
	staticResources := make([]MCPResource, 0, len(resources))
	type mcpResourceTemplate struct {
		URITemplate string                          `json:"uriTemplate"`
		Name        string                          `json:"name"`
		Description string                          `json:"description"`
		MimeType    string                          `json:"mimeType"`
		Authorize   func(ctx context.Context) error `json:"-"`
	}
	templateResources := make([]mcpResourceTemplate, 0)
	for i, res := range resources {
		quoted := regexp.QuoteMeta(res.URITemplate)
		if variable.MatchString(quoted) {
			templateResources = append(templateResources, mcpResourceTemplate{
				URITemplate: res.URITemplate,
				Name:        res.Name,
				Description: res.Description,
				MimeType:    res.MimeType,
				Authorize:   res.Authorize,
			})
		} else {
			staticResources = append(staticResources, res)
		}
		patterns[i] = regexp.MustCompile("^" + variable.ReplaceAllString(quoted, `[^/?#]+`) + "$")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			JSONRPC string
			ID      json.RawMessage
			Method  string
			Params  json.RawMessage
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": nil}
		fail := func(code int, msg string) {
			reply["error"] = map[string]any{"code": code, "message": msg}
			writeJSON(w, 200, reply)
		}
		var raw json.RawMessage
		if wire.DecodeDocument(http.MaxBytesReader(w, r.Body, wire.FieldLimit), &raw) != nil {
			fail(-32700, "Parse error")
			return
		}
		if json.Unmarshal(raw, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" {
			fail(-32600, "Invalid Request")
			return
		}
		if req.Method == "notifications/initialized" {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		if len(req.ID) == 0 || !slices.Contains([]byte(`"0123456789-`), req.ID[0]) {
			fail(-32600, "Invalid Request")
			return
		}
		reply["id"] = req.ID
		ctx := r.Context()
		switch req.Method {
		case "initialize":
			reply["result"] = map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": struct{}{}, "resources": struct{}{}},
				"serverInfo":      map[string]string{"name": serverName, "version": version},
			}
		case "ping":
			reply["result"] = map[string]any{}
		case "tools/list":
			visible := make([]MCPTool, 0, len(tools))
			for _, t := range tools {
				if t.Authorize == nil || t.Authorize(ctx) == nil {
					visible = append(visible, t)
				}
			}
			reply["result"] = map[string]any{"tools": visible}
		case "resources/list":
			visible := make([]MCPResource, 0, len(staticResources))
			for _, res := range staticResources {
				if res.Authorize == nil || res.Authorize(ctx) == nil {
					visible = append(visible, res)
				}
			}
			reply["result"] = map[string]any{"resources": visible}
		case "resources/templates/list":
			visible := make([]mcpResourceTemplate, 0, len(templateResources))
			for _, res := range templateResources {
				if res.Authorize == nil || res.Authorize(ctx) == nil {
					visible = append(visible, res)
				}
			}
			reply["result"] = map[string]any{"resourceTemplates": visible}
		case "tools/call":
			var p struct {
				Name      string
				Arguments json.RawMessage
			}
			if json.Unmarshal(req.Params, &p) != nil || p.Name == "" {
				fail(-32602, "Invalid params")
				return
			}
			i := slices.IndexFunc(tools, func(t MCPTool) bool { return t.Name == p.Name })
			if i < 0 {
				fail(-32602, "Unknown tool")
				return
			}
			if p.Arguments == nil {
				p.Arguments = json.RawMessage("{}")
			}
			var out any
			var err error
			if tools[i].Authorize != nil {
				err = tools[i].Authorize(ctx)
			}
			if err == nil {
				out, err = tools[i].Call(ctx, p.Arguments)
			}
			var data []byte
			if err == nil {
				data, err = json.Marshal(out)
			}
			text := string(data)
			if err != nil {
				e := apperr.From(err)
				text = e.Code()
				if e.Status() < 500 {
					text += ": " + e.Message()
				} else if log != nil {
					log.ErrorContext(ctx, "MCP tool failed", "tool", p.Name, "code", e.Code())
				}
			}
			reply["result"] = map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": err != nil}
		case "resources/read":
			var p struct{ URI string }
			if json.Unmarshal(req.Params, &p) != nil || p.URI == "" {
				fail(-32602, "Invalid params")
				return
			}
			i := slices.IndexFunc(resources, func(res MCPResource) bool { return res.URITemplate == p.URI })
			if i < 0 {
				i = slices.IndexFunc(patterns, func(pattern *regexp.Regexp) bool { return pattern.MatchString(p.URI) })
			}
			if i < 0 {
				fail(-32002, "Resource not found")
				return
			}
			res := resources[i]
			if res.Authorize != nil {
				if err := res.Authorize(ctx); err != nil {
					fail(-32003, apperr.From(err).Code())
					return
				}
			}
			text, err := res.Read(ctx, p.URI)
			if err != nil {
				fail(-32603, apperr.From(err).Code())
				return
			}
			reply["result"] = map[string]any{"contents": []map[string]string{{"uri": p.URI, "mimeType": res.MimeType, "text": text}}}
		default:
			fail(-32601, "Method not found")
			return
		}
		writeJSON(w, 200, reply)
	})
}
