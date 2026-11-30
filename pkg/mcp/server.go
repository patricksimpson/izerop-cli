package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/patricksimpson/izerop-cli/pkg/api"
)

const (
	protocolVersion = "2024-11-05"
	maxReadBytes    = 128 * 1024
)

// Server implements a Model Context Protocol (MCP) JSON-RPC 2.0 server over stdio.
type Server struct {
	client  *api.Client
	version string
}

// NewServer creates a new MCP server backed by an izerop API client.
func NewServer(client *api.Client, version string) *Server {
	if version == "" {
		version = "dev"
	}
	return &Server{client: client, version: version}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  interface{}     `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	InputSchema interface{} `json:"inputSchema"`
}

// Run reads newline-delimited JSON-RPC 2.0 messages from r and writes responses to w.
func (s *Server) Run(r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}

		// JSON-RPC notifications have no id and expect no response.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		resp := s.handle(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"protocolVersion": protocolVersion,
				"capabilities": map[string]interface{}{
					"tools": map[string]interface{}{},
				},
				"serverInfo": map[string]string{
					"name":    "izerop",
					"version": s.version,
				},
			},
		}
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]interface{}{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]interface{}{
				"tools": s.toolDefinitions(),
			},
		}
	case "tools/call":
		return s.handleToolCall(req)
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func (s *Server) toolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "izerop_list_files",
			Description: "List files stored in izerop, optionally filtered by directory_id.",
			InputSchema: map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"directory_id": map[string]interface{}{
						"type":        "string",
						"description": "Optional UUID of a directory to list.",
					},
				},
			},
		},
		{
			Name:        "izerop_search_files",
			Description: "Search files in izerop by filename, short code, note text, or Gemini AI vision/text summary and tags.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"query"},
				"properties": map[string]interface{}{
					"query": map[string]interface{}{
						"type":        "string",
						"description": "Search keyword or phrase.",
					},
				},
			},
		},
		{
			Name:        "izerop_upload_file",
			Description: "Upload a local file to izerop and return its metadata and short link.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]interface{}{
					"path":         map[string]interface{}{"type": "string", "description": "Absolute path to local file."},
					"name":         map[string]interface{}{"type": "string", "description": "Optional remote filename override."},
					"directory_id": map[string]interface{}{"type": "string", "description": "Optional destination directory UUID."},
					"public":       map[string]interface{}{"type": "boolean", "description": "Make the uploaded file public with a /s/ short link."},
					"expires":      map[string]interface{}{"type": "string", "description": "Optional expiry duration such as 1h, 24h, 7d, 30d."},
					"password":     map[string]interface{}{"type": "string", "description": "Optional password to protect the shared link."},
					"max_views":    map[string]interface{}{"type": "integer", "description": "Optional max view count (e.g. 1 for burn-after-reading)."},
				},
			},
		},
		{
			Name:        "izerop_create_note",
			Description: "Create or update a Markdown/text note directly in izerop and return its short link.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"name", "contents"},
				"properties": map[string]interface{}{
					"name":         map[string]interface{}{"type": "string", "description": "Note filename (e.g. summary.md)."},
					"contents":     map[string]interface{}{"type": "string", "description": "Text or Markdown contents."},
					"content_type": map[string]interface{}{"type": "string", "description": "MIME type (default text/markdown)."},
					"directory_id": map[string]interface{}{"type": "string", "description": "Optional destination directory UUID."},
					"public":       map[string]interface{}{"type": "boolean", "description": "Whether to publish with a /s/ short link."},
					"expires":      map[string]interface{}{"type": "string", "description": "Optional expiry duration (e.g. 24h, 7d)."},
					"password":     map[string]interface{}{"type": "string", "description": "Optional share password."},
					"max_views":    map[string]interface{}{"type": "integer", "description": "Optional max views."},
				},
			},
		},
		{
			Name:        "izerop_read_file",
			Description: "Read the text contents of a file in izerop by file ID (up to 128 KB).",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"file_id"},
				"properties": map[string]interface{}{
					"file_id": map[string]interface{}{"type": "string", "description": "UUID of the file to read."},
				},
			},
		},
		{
			Name:        "izerop_set_visibility",
			Description: "Change a file's public/private visibility, expiry, share password, or view limit.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"file_id", "public"},
				"properties": map[string]interface{}{
					"file_id":   map[string]interface{}{"type": "string", "description": "UUID of the file."},
					"public":    map[string]interface{}{"type": "boolean", "description": "True to make public, false to make private."},
					"expires":   map[string]interface{}{"type": "string", "description": "Optional expiry duration (e.g. 24h, 7d)."},
					"password":  map[string]interface{}{"type": "string", "description": "Optional share password."},
					"max_views": map[string]interface{}{"type": "integer", "description": "Optional max view limit."},
				},
			},
		},
	}
}

func (s *Server) handleToolCall(req rpcRequest) rpcResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
		}
	}

	if s.client == nil {
		return toolError(req.ID, "izerop API client is not configured; run 'izerop login' first")
	}

	switch params.Name {
	case "izerop_list_files":
		var args struct {
			DirectoryID string `json:"directory_id"`
		}
		_ = json.Unmarshal(params.Arguments, &args)
		files, err := s.client.ListFiles(args.DirectoryID)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, files)

	case "izerop_search_files":
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Query) == "" {
			return toolError(req.ID, "query is required")
		}
		files, err := s.client.SearchFiles(args.Query)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, files)

	case "izerop_upload_file":
		var args struct {
			Path        string `json:"path"`
			Name        string `json:"name"`
			DirectoryID string `json:"directory_id"`
			Public      *bool  `json:"public"`
			Expires     string `json:"expires"`
			Password    string `json:"password"`
			MaxViews    int    `json:"max_views"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Path) == "" {
			return toolError(req.ID, "path is required")
		}
		info, err := os.Lstat(args.Path)
		if err != nil {
			return toolError(req.ID, fmt.Sprintf("cannot access %s: %v", args.Path, err))
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return toolError(req.ID, "path must be a regular file (not a directory or symlink)")
		}
		extra := map[string]string{}
		if args.Public != nil {
			extra["public"] = strconv.FormatBool(*args.Public)
		}
		if args.Expires != "" {
			if secs, err := parseDuration(args.Expires); err == nil && secs > 0 {
				extra["expires_in"] = strconv.Itoa(secs)
			} else if err != nil {
				return toolError(req.ID, err.Error())
			}
		}
		if args.Password != "" {
			extra["share_password"] = args.Password
		}
		if args.MaxViews > 0 {
			extra["max_views"] = strconv.Itoa(args.MaxViews)
		}
		file, err := s.client.UploadFileWithOptions(args.Path, args.DirectoryID, args.Name, extra)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, file)

	case "izerop_create_note":
		var args struct {
			Name        string `json:"name"`
			Contents    string `json:"contents"`
			ContentType string `json:"content_type"`
			DirectoryID string `json:"directory_id"`
			Public      *bool  `json:"public"`
			Expires     string `json:"expires"`
			Password    string `json:"password"`
			MaxViews    int    `json:"max_views"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Name) == "" {
			return toolError(req.ID, "name and contents are required")
		}
		ct := args.ContentType
		if ct == "" {
			ct = "text/markdown"
		}
		extra := map[string]string{}
		if args.Public != nil {
			extra["public"] = strconv.FormatBool(*args.Public)
		}
		if args.Expires != "" {
			if secs, err := parseDuration(args.Expires); err == nil && secs > 0 {
				extra["expires_in"] = strconv.Itoa(secs)
			} else if err != nil {
				return toolError(req.ID, err.Error())
			}
		}
		if args.Password != "" {
			extra["share_password"] = args.Password
		}
		if args.MaxViews > 0 {
			extra["max_views"] = strconv.Itoa(args.MaxViews)
		}
		file, err := s.client.CreateTextFileWithOptions(args.Name, args.Contents, args.DirectoryID, ct, extra)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, file)

	case "izerop_read_file":
		var args struct {
			FileID string `json:"file_id"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.FileID) == "" {
			return toolError(req.ID, "file_id is required")
		}
		var buf bytes.Buffer
		if _, err := s.client.DownloadFile(args.FileID, &buf); err != nil {
			return toolError(req.ID, err.Error())
		}
		content := buf.Bytes()
		truncated := false
		if len(content) > maxReadBytes {
			content = content[:maxReadBytes]
			truncated = true
		}
		text := string(content)
		if truncated {
			text += "\n\n[truncated at 128 KB]"
		}
		return toolText(req.ID, text)

	case "izerop_set_visibility":
		var args struct {
			FileID   string `json:"file_id"`
			Public   bool   `json:"public"`
			Expires  string `json:"expires"`
			Password string `json:"password"`
			MaxViews int    `json:"max_views"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.FileID) == "" {
			return toolError(req.ID, "file_id is required")
		}
		updates := map[string]string{
			"public": strconv.FormatBool(args.Public),
		}
		if args.Expires != "" {
			if secs, err := parseDuration(args.Expires); err == nil && secs > 0 {
				updates["expires_in"] = strconv.Itoa(secs)
			} else if err != nil {
				return toolError(req.ID, err.Error())
			}
		}
		if args.Password != "" {
			updates["share_password"] = args.Password
		}
		if args.MaxViews > 0 {
			updates["max_views"] = strconv.Itoa(args.MaxViews)
		}
		file, err := s.client.UpdateFile(args.FileID, updates)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, file)

	default:
		return toolError(req.ID, "unknown tool: "+params.Name)
	}
}

func toolJSON(id json.RawMessage, v interface{}) rpcResponse {
	b, _ := json.MarshalIndent(v, "", "  ")
	return toolText(id, string(b))
}

func toolText(id json.RawMessage, text string) rpcResponse {
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]interface{}{
			"content": []map[string]string{
				{"type": "text", "text": text},
			},
		},
	}
}

func toolError(id json.RawMessage, msg string) rpcResponse {
	return rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result: map[string]interface{}{
			"isError": true,
			"content": []map[string]string{
				{"type": "text", "text": msg},
			},
		},
	}
}

func parseDuration(raw string) (int, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 86400, nil
	}
	if strings.HasSuffix(s, "h") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "h"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 3600, nil
	}
	if strings.HasSuffix(s, "m") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "m"))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("invalid duration: %s", raw)
		}
		return n * 60, nil
	}
	n, err := strconv.Atoi(strings.TrimSuffix(s, "s"))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid duration: %s", raw)
	}
	return n, nil
}
