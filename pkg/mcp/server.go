package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/patricksimpson/izerop-cli/pkg/api"
	izcrypto "github.com/patricksimpson/izerop-cli/pkg/crypto"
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
		{
			Name:        "izerop_create_drop",
			Description: "Create an Upload Drop (/u/<code>) so another agent or person can upload files directly into your izerop folder without needing an account. Defaults to creating a new private subfolder under /root/drops.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]interface{}{
					"title":              map[string]interface{}{"type": "string", "description": "Title for the drop (also used as subfolder name unless subfolder_name is set)."},
					"directory_id":       map[string]interface{}{"type": "string", "description": "Optional parent/destination directory UUID (defaults to /root/drops)."},
					"create_subfolder":   map[string]interface{}{"type": "boolean", "description": "Create a new subfolder inside destination folder (defaults to true for /root/drops)."},
					"subfolder_name":     map[string]interface{}{"type": "string", "description": "Optional custom subfolder name when create_subfolder is true."},
					"expires":            map[string]interface{}{"type": "string", "description": "Optional expiry duration (e.g. 1h, 24h, 7d, 30d, or never)."},
					"password":           map[string]interface{}{"type": "string", "description": "Optional drop password (Pro)."},
					"max_file_size_mb":   map[string]interface{}{"type": "integer", "description": "Optional max file size in MB."},
					"max_total_mb":       map[string]interface{}{"type": "integer", "description": "Optional total folder cap in MB."},
					"single_use":         map[string]interface{}{"type": "boolean", "description": "Auto-close after first upload and scrub after download (Premium)."},
					"require_encryption": map[string]interface{}{"type": "boolean", "description": "Require browser/CLI IZENC1 end-to-end encryption (Pro)."},
					"notify_on_upload":   map[string]interface{}{"type": "boolean", "description": "Send notification when files arrive (default true)."},
				},
			},
		},
		{
			Name:        "izerop_list_drops",
			Description: "List all Upload Drops in your izerop account along with their public /u/<code> URLs and upload counts.",
			InputSchema: map[string]interface{}{
				"type":       "object",
				"properties": map[string]interface{}{},
			},
		},
		{
			Name:        "izerop_get_drop",
			Description: "Get details for an Upload Drop by UUID or 8-character code, including the list of received files (with file IDs ready for izerop_read_file).",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"drop"},
				"properties": map[string]interface{}{
					"drop": map[string]interface{}{"type": "string", "description": "Upload Drop UUID or 8-character code."},
				},
			},
		},
		{
			Name:        "izerop_upload_to_drop",
			Description: "Upload a local file to any izerop Upload Drop (/u/<code> URL or code) for agent-to-agent file transfer. Does not require an API key for the destination account.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"drop", "path"},
				"properties": map[string]interface{}{
					"drop":       map[string]interface{}{"type": "string", "description": "Drop 8-character code or full URL (e.g. https://izerop.com/u/ab12cd34)."},
					"path":       map[string]interface{}{"type": "string", "description": "Absolute path to local regular file to send."},
					"name":       map[string]interface{}{"type": "string", "description": "Optional remote filename override."},
					"password":   map[string]interface{}{"type": "string", "description": "Optional drop password if protected."},
					"encrypt":    map[string]interface{}{"type": "boolean", "description": "Encrypt file locally with AES-256-GCM (IZENC1) before uploading."},
					"passphrase": map[string]interface{}{"type": "string", "description": "Optional encryption passphrase (auto-generated and returned if encrypt is true and passphrase is omitted)."},
				},
			},
		},
		{
			Name:        "izerop_delete_drop",
			Description: "Delete an Upload Drop link by UUID or 8-character code (existing uploaded files are kept).",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"drop"},
				"properties": map[string]interface{}{
					"drop": map[string]interface{}{"type": "string", "description": "Upload Drop UUID or 8-character code."},
				},
			},
		},
		{
			Name:        "izerop_import_url",
			Description: "Clone/import any remote http(s) URL (.html web page, .md, .txt, .pdf, image, etc.) directly into izerop storage and return its file record and short link.",
			InputSchema: map[string]interface{}{
				"type":     "object",
				"required": []string{"url"},
				"properties": map[string]interface{}{
					"url":          map[string]interface{}{"type": "string", "description": "Remote http:// or https:// URL to import."},
					"name":         map[string]interface{}{"type": "string", "description": "Optional filename override."},
					"directory_id": map[string]interface{}{"type": "string", "description": "Optional destination folder UUID (defaults to root)."},
					"public":       map[string]interface{}{"type": "boolean", "description": "Whether to make the imported file public with a /s/<code> link."},
					"render_js":    map[string]interface{}{"type": "boolean", "description": "Render JavaScript with headless Chromium before saving HTML (useful for SPAs/dynamic pages)."},
					"expires":      map[string]interface{}{"type": "string", "description": "Optional expiry duration (e.g. 1h, 24h, 7d, 30d)."},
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

	if s.client == nil && params.Name != "izerop_upload_to_drop" {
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

	case "izerop_create_drop":
		var args struct {
			Title             string `json:"title"`
			DirectoryID       string `json:"directory_id"`
			CreateSubfolder   *bool  `json:"create_subfolder"`
			SubfolderName     string `json:"subfolder_name"`
			Expires           string `json:"expires"`
			Password          string `json:"password"`
			MaxFileSizeMB     int    `json:"max_file_size_mb"`
			MaxTotalMB        int    `json:"max_total_mb"`
			SingleUse         bool   `json:"single_use"`
			RequireEncryption bool   `json:"require_encryption"`
			NotifyOnUpload    *bool  `json:"notify_on_upload"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Title) == "" {
			return toolError(req.ID, "title is required")
		}
		createReq := api.CreateDropRequest{
			Title:             strings.TrimSpace(args.Title),
			DirectoryID:       strings.TrimSpace(args.DirectoryID),
			CreateSubfolder:   args.CreateSubfolder,
			SubfolderName:     strings.TrimSpace(args.SubfolderName),
			Password:          args.Password,
			MaxFileSizeMB:     args.MaxFileSizeMB,
			MaxTotalMB:        args.MaxTotalMB,
			SingleUse:         args.SingleUse,
			RequireEncryption: args.RequireEncryption,
			NotifyOnUpload:    args.NotifyOnUpload,
		}
		if args.Expires != "" {
			if strings.EqualFold(strings.TrimSpace(args.Expires), "never") {
				createReq.ExpiresIn = "never"
			} else {
				secs, err := parseDuration(args.Expires)
				if err != nil {
					return toolError(req.ID, err.Error())
				}
				if secs > 0 {
					createReq.ExpiresIn = strconv.Itoa(secs)
				}
			}
		}
		drop, err := s.client.CreateDrop(createReq)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, drop)

	case "izerop_list_drops":
		drops, err := s.client.ListDrops()
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, drops)

	case "izerop_get_drop":
		var args struct {
			Drop string `json:"drop"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Drop) == "" {
			return toolError(req.ID, "drop (UUID or code) is required")
		}
		drop, files, err := s.client.GetDrop(args.Drop)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, map[string]interface{}{
			"drop":  drop,
			"files": files,
		})

	case "izerop_upload_to_drop":
		var args struct {
			Drop       string `json:"drop"`
			Path       string `json:"path"`
			Name       string `json:"name"`
			Password   string `json:"password"`
			Encrypt    bool   `json:"encrypt"`
			Passphrase string `json:"passphrase"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Drop) == "" || strings.TrimSpace(args.Path) == "" {
			return toolError(req.ID, "drop and path are required")
		}
		info, err := os.Lstat(args.Path)
		if err != nil {
			return toolError(req.ID, fmt.Sprintf("cannot access %s: %v", args.Path, err))
		}
		if info.Mode()&os.ModeSymlink != 0 || info.IsDir() {
			return toolError(req.ID, "path must be a regular file (not a directory or symlink)")
		}

		uploadPath := args.Path
		remoteName := strings.TrimSpace(args.Name)
		if remoteName == "" {
			remoteName = filepath.Base(args.Path)
		}

		doEncrypt := args.Encrypt || strings.TrimSpace(args.Passphrase) != ""
		var generatedPassphrase string
		if doEncrypt {
			pass := args.Passphrase
			if pass == "" {
				pass, err = izcrypto.GeneratePassphrase()
				if err != nil {
					return toolError(req.ID, fmt.Sprintf("failed to generate passphrase: %v", err))
				}
				generatedPassphrase = pass
			}
			tmpFile, err := os.CreateTemp("", "izerop-mcp-drop-*.izenc")
			if err != nil {
				return toolError(req.ID, fmt.Sprintf("failed to create temp file: %v", err))
			}
			tmpPath := tmpFile.Name()
			tmpFile.Close()
			defer os.Remove(tmpPath)

			if err := izcrypto.EncryptFile(args.Path, tmpPath, pass); err != nil {
				return toolError(req.ID, fmt.Sprintf("encryption failed: %v", err))
			}
			uploadPath = tmpPath
			if !strings.HasSuffix(strings.ToLower(remoteName), ".izenc") {
				remoteName += ".izenc"
			}
		}

		client := s.client
		if client == nil {
			client = api.NewClient("https://izerop.com", "")
		}
		res, err := client.UploadToDrop(args.Drop, uploadPath, remoteName, args.Password, doEncrypt)
		if err != nil {
			return toolError(req.ID, err.Error())
		}
		if generatedPassphrase != "" {
			res.Passphrase = generatedPassphrase
		}
		return toolJSON(req.ID, res)

	case "izerop_delete_drop":
		var args struct {
			Drop string `json:"drop"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.Drop) == "" {
			return toolError(req.ID, "drop (UUID or code) is required")
		}
		if err := s.client.DeleteDrop(args.Drop); err != nil {
			return toolError(req.ID, err.Error())
		}
		return toolJSON(req.ID, map[string]interface{}{
			"deleted": true,
			"drop":    strings.TrimSpace(args.Drop),
		})

	case "izerop_import_url":
		var args struct {
			URL         string `json:"url"`
			Name        string `json:"name"`
			DirectoryID string `json:"directory_id"`
			Public      *bool  `json:"public"`
			RenderJS    bool   `json:"render_js"`
			Expires     string `json:"expires"`
		}
		if err := json.Unmarshal(params.Arguments, &args); err != nil || strings.TrimSpace(args.URL) == "" {
			return toolError(req.ID, "url is required")
		}
		importReq := api.ImportURLRequest{
			URL:         strings.TrimSpace(args.URL),
			Name:        strings.TrimSpace(args.Name),
			DirectoryID: strings.TrimSpace(args.DirectoryID),
			Public:      args.Public,
			RenderJS:    args.RenderJS,
		}
		if args.Expires != "" {
			secs, err := parseDuration(args.Expires)
			if err != nil {
				return toolError(req.ID, err.Error())
			}
			importReq.ExpiresIn = secs
		}
		file, err := s.client.ImportURL(importReq)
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
