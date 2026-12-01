package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestImportURL(t *testing.T) {
	var gotAuth string
	var gotReq ImportURLRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/v1/files/import_url" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"file": map[string]interface{}{
				"id":           "f-123",
				"name":         "guide.md",
				"size":         128,
				"content_type": "text/markdown",
				"public":       true,
				"short_url":    "https://izerop.com/s/abc123",
			},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "tok-xyz")
	pub := true
	file, err := c.ImportURL(ImportURLRequest{
		URL:         "https://example.com/guide.md",
		DirectoryID: "dir-1",
		Name:        "guide.md",
		Public:      &pub,
		ExpiresIn:   3600,
	})
	if err != nil {
		t.Fatalf("ImportURL failed: %v", err)
	}
	if gotAuth != "Bearer tok-xyz" {
		t.Fatalf("unexpected auth header: %q", gotAuth)
	}
	if gotReq.URL != "https://example.com/guide.md" || gotReq.DirectoryID != "dir-1" || gotReq.ExpiresIn != 3600 {
		t.Fatalf("unexpected request payload: %+v", gotReq)
	}
	if file.ID != "f-123" || file.Name != "guide.md" || file.ShortURL != "https://izerop.com/s/abc123" {
		t.Fatalf("unexpected file response: %+v", file)
	}
}
