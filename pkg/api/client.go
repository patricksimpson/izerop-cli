package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// truncateBody limits error response bodies to prevent token leakage in logs.
func truncateBody(body []byte, maxLen int) string {
	s := string(body)
	if len(s) > maxLen {
		return s[:maxLen] + "...(truncated)"
	}
	return s
}

// Client communicates with the izerop API.
type Client struct {
	BaseURL    string
	Token      string
	ClientKey  string
	HTTPClient *http.Client
}

// NewClient creates a new API client.
func NewClient(baseURL, token string) *Client {
	return &Client{
		BaseURL: baseURL,
		Token:   token,
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}
}

// do executes an authenticated HTTP request.
func (c *Client) do(method, path string, body io.Reader) (*http.Response, error) {
	url := fmt.Sprintf("%s%s", c.BaseURL, path)
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.ClientKey != "" {
		req.Header.Set("X-Client-Key", c.ClientKey)
	}

	return c.HTTPClient.Do(req)
}

// SyncStatus represents the response from /api/v1/sync/status.
type SyncStatus struct {
	FileCount      int    `json:"file_count"`
	DirectoryCount int    `json:"directory_count"`
	TotalSize      int64  `json:"total_size"`
	StorageLimit   int64  `json:"storage_limit"`
	Cursor         string `json:"cursor"`
	LastSync       string `json:"last_sync"`
}

// GetSyncStatus fetches the current sync status.
func (c *Client) GetSyncStatus() (*SyncStatus, error) {
	resp, err := c.do("GET", "/api/v1/sync/status", nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var status SyncStatus
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &status, nil
}

// FileEntry represents a file from /api/v1/files.
type FileEntry struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	DirectoryID  string `json:"directory_id"`
	Size         int64  `json:"size"`
	ContentType  string `json:"content_type"`
	ContentHash  string `json:"content_hash,omitempty"`
	URL          string `json:"url,omitempty"`
	StableURL    string `json:"stable_url,omitempty"`
	ShortCode    string `json:"short_code,omitempty"`
	ShortURL     string `json:"short_url,omitempty"`
	ViewsCount        int    `json:"views_count"`
	MaxViews          *int   `json:"max_views,omitempty"`
	PasswordProtected bool   `json:"password_protected,omitempty"`
	LastViewedAt      string `json:"last_viewed_at,omitempty"`
	AISummary         string `json:"ai_summary,omitempty"`
	AITags            string `json:"ai_tags,omitempty"`
	VersionCount      int    `json:"version_count"`
	ExpiresAt    string `json:"expires_at,omitempty"`
	Public       bool   `json:"public"`
	HasBinary    bool   `json:"has_binary"`
	HasText      bool   `json:"has_text"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// FileVersion represents an archived version of a file.
type FileVersion struct {
	ID            string `json:"id"`
	VersionNumber int    `json:"version_number"`
	Size          int64  `json:"size"`
	ContentType   string `json:"content_type"`
	ContentHash   string `json:"content_hash,omitempty"`
	URL           string `json:"url,omitempty"`
	ShortURL      string `json:"short_url,omitempty"`
	CreatedAt     string `json:"created_at"`
}

// GetFile fetches a single file by ID.
func (c *Client) GetFile(fileID string) (*FileEntry, error) {
	path := fmt.Sprintf("/api/v1/files/%s", fileID)
	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var wrapper struct {
		File FileEntry `json:"file"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &wrapper.File, nil
}

// ListFiles fetches the file listing.
func (c *Client) ListFiles(directoryID string) ([]FileEntry, error) {
	path := "/api/v1/files"
	if directoryID != "" {
		path = fmt.Sprintf("/api/v1/files?directory_id=%s", directoryID)
	}

	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var wrapper struct {
		Files []FileEntry `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return wrapper.Files, nil
}

// SearchFiles searches remote files by name, short code, or contents.
func (c *Client) SearchFiles(query string) ([]FileEntry, error) {
	path := fmt.Sprintf("/api/v1/files?q=%s", url.QueryEscape(query))
	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, truncateBody(body, 200))
	}

	var wrapper struct {
		Files []FileEntry `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return wrapper.Files, nil
}

// ListFileVersions fetches archived versions of a file.
func (c *Client) ListFileVersions(fileID string) (int, []FileVersion, error) {
	path := fmt.Sprintf("/api/v1/files/%s/versions", fileID)
	resp, err := c.do("GET", path, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return 0, nil, fmt.Errorf("unexpected status %d: %s", resp.StatusCode, truncateBody(body, 200))
	}

	var wrapper struct {
		CurrentVersion int           `json:"current_version"`
		Versions       []FileVersion `json:"versions"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return 0, nil, fmt.Errorf("could not decode response: %w", err)
	}

	return wrapper.CurrentVersion, wrapper.Versions, nil
}

// Directory represents a directory from /api/v1/directories.
type Directory struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Path      string  `json:"path"`
	ParentID  *string `json:"parent_id"`
	Public    bool    `json:"public"`
	FileCount int     `json:"file_count"`
	CreatedAt string  `json:"created_at"`
	UpdatedAt string  `json:"updated_at"`
}

// ListDirectories fetches the directory listing.
func (c *Client) ListDirectories() ([]Directory, error) {
	resp, err := c.do("GET", "/api/v1/directories", nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var wrapper struct {
		Directories []Directory `json:"directories"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return wrapper.Directories, nil
}

// ManifestEntry represents a file in the server manifest.
type ManifestEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	DirectoryID string `json:"directory_id"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	ContentHash string `json:"content_hash"`
	HasText     bool   `json:"has_text"`
	HasBinary   bool   `json:"has_binary"`
	UpdatedAt   string `json:"updated_at"`
}

// ManifestDir represents a directory in the server manifest.
type ManifestDir struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	ParentID  string `json:"parent_id"`
	UpdatedAt string `json:"updated_at"`
}

// ManifestResponse is the response from /api/v1/sync/manifest.
type ManifestResponse struct {
	Files       []ManifestEntry `json:"files"`
	Directories []ManifestDir   `json:"directories"`
	GeneratedAt string          `json:"generated_at"`
}

// GetManifest fetches the full file/directory manifest from the server.
func (c *Client) GetManifest(root string) (*ManifestResponse, error) {
	path := "/api/v1/sync/manifest"
	if root != "" {
		path = fmt.Sprintf("%s?root=%s", path, root)
	}

	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("manifest failed (status %d): %s", resp.StatusCode, string(body))
	}

	var result ManifestResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &result, nil
}

// Change represents a single change from the sync/changes API.
type Change struct {
	Type        string `json:"type"`
	Action      string `json:"action"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Path        string `json:"path"`
	DirectoryID string `json:"directory_id"`
	ParentID    string `json:"parent_id"`
	Size        int64  `json:"size"`
	ContentType string `json:"content_type"`
	ContentHash string `json:"content_hash,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

// ChangesResponse is the response from /api/v1/sync/changes.
type ChangesResponse struct {
	Changes []Change `json:"changes"`
	Cursor  string   `json:"cursor"`
	HasMore bool     `json:"has_more"`
}

// GetChanges fetches changes since the given cursor.
func (c *Client) GetChanges(cursor string) (*ChangesResponse, error) {
	path := "/api/v1/sync/changes"
	if cursor != "" {
		path = fmt.Sprintf("%s?since=%s", path, cursor)
	}

	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var result ChangesResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &result, nil
}

// UploadFile uploads a local file to the server.
func (c *Client) UploadFile(localPath, directoryID, name string) (*FileEntry, error) {
	return c.UploadFileWithOptions(localPath, directoryID, name, nil)
}

// UploadFileWithOptions uploads a local file with optional extra form fields (e.g., "public" => "true").
func (c *Client) UploadFileWithOptions(localPath, directoryID, name string, extraFields map[string]string) (*FileEntry, error) {
	f, err := os.Open(localPath)
	if err != nil {
		return nil, fmt.Errorf("could not open file: %w", err)
	}
	defer f.Close()

	if name == "" {
		name = filepath.Base(localPath)
	}

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		return nil, fmt.Errorf("could not create form file: %w", err)
	}

	if _, err := io.Copy(part, f); err != nil {
		return nil, fmt.Errorf("could not copy file data: %w", err)
	}

	if directoryID != "" {
		writer.WriteField("directory_id", directoryID)
	}
	writer.WriteField("name", name)
	for k, v := range extraFields {
		writer.WriteField(k, v)
	}
	writer.Close()

	url := fmt.Sprintf("%s/api/v1/files", c.BaseURL)
	req, err := http.NewRequest("POST", url, &body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if c.ClientKey != "" {
		req.Header.Set("X-Client-Key", c.ClientKey)
	}

	// Scale timeout based on payload size: 30s base + 30s per 10MB
	payloadSize := int64(body.Len())
	uploadTimeout := 30*time.Second + time.Duration(payloadSize/(10*1024*1024))*30*time.Second
	if uploadTimeout < 60*time.Second {
		uploadTimeout = 60 * time.Second
	}
	uploadClient := &http.Client{Timeout: uploadTimeout}

	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("upload request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("upload failed (status %d): %s", resp.StatusCode, truncateBody(respBody, 500))
	}

	var wrapper struct {
		File FileEntry `json:"file"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &wrapper.File, nil
}

// DownloadFile downloads a file by ID and writes it to the given writer.
// Returns the suggested filename from Content-Disposition if available.
func (c *Client) DownloadFile(fileID string, dest io.Writer) (string, error) {
	// Strip auth headers when redirected to S3/external hosts
	client := &http.Client{
		Timeout: 120 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many redirects")
			}
			// Strip Authorization header when redirecting to a different host (e.g., S3)
			if len(via) > 0 && req.URL.Host != via[0].URL.Host {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}

	url := fmt.Sprintf("%s/api/v1/files/%s/download", c.BaseURL, fileID)
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("download failed (status %d): %s", resp.StatusCode, string(body))
	}

	// Try to get filename from Content-Disposition header
	filename := parseContentDispositionFilename(resp.Header.Get("Content-Disposition"))

	if _, err := io.Copy(dest, resp.Body); err != nil {
		return filename, fmt.Errorf("error writing file: %w", err)
	}

	return filename, nil
}

func parseContentDispositionFilename(cd string) string {
	if strings.TrimSpace(cd) == "" {
		return ""
	}
	if _, params, err := mime.ParseMediaType(cd); err == nil {
		if name := strings.TrimSpace(params["filename"]); name != "" {
			base := filepath.Base(name)
			if base != "." && base != string(filepath.Separator) {
				return base
			}
		}
	}
	if i := bytes.Index([]byte(cd), []byte("filename=")); i >= 0 {
		raw := string([]byte(cd)[i+9:])
		if semi := strings.IndexByte(raw, ';'); semi >= 0 {
			raw = raw[:semi]
		}
		raw = strings.Trim(raw, `"' `)
		if raw != "" {
			base := filepath.Base(raw)
			if base != "." && base != string(filepath.Separator) {
				return base
			}
		}
	}
	return ""
}

// CreateTextFile creates a text file (stored in DB, not S3).
func (c *Client) CreateTextFile(name, contents, directoryID, contentType string) (*FileEntry, error) {
	return c.CreateTextFileWithOptions(name, contents, directoryID, contentType, nil)
}

// CreateTextFileWithOptions creates a text file with optional extra fields (e.g. public, expires_in, share_password, max_views).
func (c *Client) CreateTextFileWithOptions(name, contents, directoryID, contentType string, extraFields map[string]string) (*FileEntry, error) {
	if contentType == "" {
		contentType = "text/plain"
	}
	payload := map[string]string{
		"name":         name,
		"contents":     contents,
		"directory_id": directoryID,
		"content_type": contentType,
	}
	for k, v := range extraFields {
		payload[k] = v
	}
	data, _ := json.Marshal(payload)
	resp, err := c.do("POST", "/api/v1/files/text", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("create text file failed (status %d): %s", resp.StatusCode, string(body))
	}

	var wrapper struct {
		File FileEntry `json:"file"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.File, nil
}

// ErrConflict is returned when the server rejects an update due to a stale If-Match.
type ErrConflict struct {
	CurrentHash string
}

func (e *ErrConflict) Error() string {
	return fmt.Sprintf("conflict: server has hash %s", e.CurrentHash)
}

// UpdateFile updates a file's contents or metadata.
// If ifMatch is non-empty, sends an If-Match header for optimistic concurrency.
func (c *Client) UpdateFile(fileID string, updates map[string]string) (*FileEntry, error) {
	return c.UpdateFileWithETag(fileID, updates, "")
}

// UpdateFileWithETag updates a file with optional optimistic concurrency via If-Match.
// Returns ErrConflict if the server responds with 409 (file was modified by another client).
func (c *Client) UpdateFileWithETag(fileID string, updates map[string]string, ifMatch string) (*FileEntry, error) {
	data, _ := json.Marshal(updates)

	url := fmt.Sprintf("%s/api/v1/files/%s", c.BaseURL, fileID)
	req, err := http.NewRequest("PATCH", url, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.ClientKey != "" {
		req.Header.Set("X-Client-Key", c.ClientKey)
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", fmt.Sprintf(`"%s"`, ifMatch))
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusConflict {
		var conflictResp struct {
			CurrentHash string `json:"current_hash"`
		}
		json.NewDecoder(resp.Body).Decode(&conflictResp)
		return nil, &ErrConflict{CurrentHash: conflictResp.CurrentHash}
	}

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("update file failed (status %d): %s", resp.StatusCode, string(body))
	}

	var wrapper struct {
		File FileEntry `json:"file"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.File, nil
}

// SetFileVisibility sets a file's public/private status.
func (c *Client) SetFileVisibility(fileID string, public bool) (*FileEntry, error) {
	val := "false"
	if public {
		val = "true"
	}
	return c.UpdateFile(fileID, map[string]string{"public": val})
}

// DeleteFile soft-deletes a file by ID.
func (c *Client) DeleteFile(fileID string) error {
	resp, err := c.do("DELETE", fmt.Sprintf("/api/v1/files/%s", fileID), nil)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete failed (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// DeleteDirectory soft-deletes a directory by ID.
func (c *Client) DeleteDirectory(dirID string) error {
	resp, err := c.do("DELETE", fmt.Sprintf("/api/v1/directories/%s", dirID), nil)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("delete failed (status %d): %s", resp.StatusCode, string(body))
	}
	return nil
}

// MoveFile moves/renames a file (updates name and/or directory).
func (c *Client) MoveFile(fileID string, newName string, newDirID string) (*FileEntry, error) {
	updates := make(map[string]string)
	if newName != "" {
		updates["name"] = newName
	}
	if newDirID != "" {
		updates["directory_id"] = newDirID
	}
	return c.UpdateFile(fileID, updates)
}

// CreateDirectory creates a new directory on the server.
func (c *Client) CreateDirectory(name, parentID string) (*Directory, error) {
	payload := map[string]string{"name": name}
	if parentID != "" {
		payload["user_directory_id"] = parentID
	}

	data, _ := json.Marshal(payload)
	resp, err := c.do("POST", "/api/v1/directories", bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		respBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("create directory failed (status %d): %s", resp.StatusCode, truncateBody(respBody, 500))
	}

	var wrapper struct {
		Directory Directory `json:"directory"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}

	return &wrapper.Directory, nil
}

// SyncClientInfo represents a registered sync client.
type SyncClientInfo struct {
	ID        string `json:"id"`
	ClientKey string `json:"client_key"`
	Name      string `json:"name"`
	Platform  string `json:"platform"`
	Version   string `json:"version"`
	LastSeenAt string `json:"last_seen_at"`
}

// RegisterClient registers or updates a sync client with the server.
func (c *Client) RegisterClient(clientKey, name, platform, version string) (*SyncClientInfo, error) {
	data, _ := json.Marshal(map[string]string{
		"client_key": clientKey,
		"name":       name,
		"platform":   platform,
		"version":    version,
	})
	resp, err := c.do("POST", "/api/v1/sync/client", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var info SyncClientInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}

// UpdateClientName updates the name of the current sync client.
func (c *Client) UpdateClientName(clientKey, name string) (*SyncClientInfo, error) {
	data, _ := json.Marshal(map[string]string{
		"client_key": clientKey,
		"name":       name,
	})
	resp, err := c.do("PATCH", "/api/v1/sync/client", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}

	var info SyncClientInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, err
	}
	return &info, nil
}
