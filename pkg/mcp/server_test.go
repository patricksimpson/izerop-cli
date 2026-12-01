package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patricksimpson/izerop-cli/pkg/api"
)

func TestInitializeAndListTools(t *testing.T) {
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	srv := NewServer(nil, "test-1.0")
	if err := srv.Run(strings.NewReader(input), &out); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d: %s", len(lines), out.String())
	}

	var initResp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("unmarshal init: %v", err)
	}
	if initResp.Result.ServerInfo.Name != "izerop" {
		t.Fatalf("unexpected server name: %+v", initResp.Result)
	}

	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 12 {
		t.Fatalf("expected 12 MCP tools, got %d", len(listResp.Result.Tools))
	}
}

func TestDropMCPToolsEndToEnd(t *testing.T) {
	var createdTitle string
	var createdExpires string
	var receivedEncrypted bool
	var receivedMagic string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/v1/drops":
			var req api.CreateDropRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			createdTitle = req.Title
			createdExpires = req.ExpiresIn
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"drop": api.Drop{
					ID:            "drop-uuid-1",
					Code:          "ab12cd34",
					Title:         req.Title,
					PublicURL:     "https://izerop.com/u/ab12cd34",
					UploadURL:     "https://izerop.com/u/ab12cd34/upload",
					DirectoryPath: "/root/drops/" + req.Title,
					Active:        true,
					Status:        "Active",
				},
			})
		case r.Method == "GET" && r.URL.Path == "/api/v1/drops":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"drops": []api.Drop{{ID: "drop-uuid-1", Code: "ab12cd34", Title: createdTitle}},
			})
		case r.Method == "GET" && r.URL.Path == "/api/v1/drops/ab12cd34":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"drop":  api.Drop{ID: "drop-uuid-1", Code: "ab12cd34", Title: createdTitle, UploadsCount: 1},
				"files": []api.DropFile{{ID: "file-uuid-1", Name: "artifact.txt.izenc", Size: 120, ClientEncrypted: true}},
			})
		case r.Method == "POST" && r.URL.Path == "/u/ab12cd34/upload":
			if err := r.ParseMultipartForm(10 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			receivedEncrypted = r.FormValue("client_encrypted") == "1"
			f, _, err := r.FormFile("file")
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if len(data) >= 6 {
				receivedMagic = string(data[:6])
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.DropUploadResult{
				Status:    "complete",
				Name:      r.FormValue("filename"),
				Size:      int64(len(data)),
				Encrypted: receivedEncrypted,
			})
		case r.Method == "DELETE" && r.URL.Path == "/api/v1/drops/ab12cd34":
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "Upload drop deleted"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tmpDir := t.TempDir()
	samplePath := filepath.Join(tmpDir, "artifact.txt")
	if err := os.WriteFile(samplePath, []byte("agent handoff payload"), 0600); err != nil {
		t.Fatal(err)
	}

	call := func(id int, name string, args map[string]interface{}) string {
		b, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      name,
				"arguments": args,
			},
		})
		return string(b)
	}

	input := strings.Join([]string{
		call(1, "izerop_create_drop", map[string]interface{}{"title": "Agent Handoff", "expires": "2h", "single_use": true}),
		call(2, "izerop_upload_to_drop", map[string]interface{}{"drop": ts.URL + "/u/ab12cd34", "path": samplePath, "encrypt": true}),
		call(3, "izerop_list_drops", map[string]interface{}{}),
		call(4, "izerop_get_drop", map[string]interface{}{"drop": "ab12cd34"}),
		call(5, "izerop_delete_drop", map[string]interface{}{"drop": "ab12cd34"}),
	}, "\n") + "\n"

	var out bytes.Buffer
	client := api.NewClient(ts.URL, "test-jwt")
	srv := NewServer(client, "test-2.0")
	if err := srv.Run(strings.NewReader(input), &out); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 responses, got %d:\n%s", len(lines), out.String())
	}
	for i, line := range lines {
		if strings.Contains(line, `"isError":true`) {
			t.Fatalf("tool call %d returned error: %s", i+1, line)
		}
	}

	if createdTitle != "Agent Handoff" || createdExpires != "7200" {
		t.Fatalf("unexpected create args: title=%q expires=%q", createdTitle, createdExpires)
	}
	if !receivedEncrypted || receivedMagic != "IZENC1" {
		t.Fatalf("expected IZENC1 encrypted upload, got encrypted=%v magic=%q", receivedEncrypted, receivedMagic)
	}
	if !strings.Contains(lines[1], `\"passphrase\": \"`) {
		t.Fatalf("expected auto-generated passphrase in upload response: %s", lines[1])
	}
	if !strings.Contains(lines[3], `artifact.txt.izenc`) {
		t.Fatalf("expected received file in get_drop response: %s", lines[3])
	}
}
