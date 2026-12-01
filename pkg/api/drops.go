package api

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	dropDirectMaxBytes = 8 * 1024 * 1024
	dropChunkSizeBytes = 5 * 1024 * 1024
)

// Drop represents an Upload Drop from /api/v1/drops.
type Drop struct {
	ID                string  `json:"id"`
	Code              string  `json:"code"`
	Title             string  `json:"title"`
	PublicURL         string  `json:"public_url"`
	UploadURL         string  `json:"upload_url"`
	DirectoryID       string  `json:"directory_id"`
	DirectoryPath     string  `json:"directory_path"`
	Active            bool    `json:"active"`
	Status            string  `json:"status"`
	AcceptingUploads  bool    `json:"accepting_uploads"`
	SingleUse         bool    `json:"single_use"`
	Used              bool    `json:"used"`
	UsedAt            *string `json:"used_at,omitempty"`
	RequireEncryption bool    `json:"require_encryption"`
	PasswordProtected bool    `json:"password_protected"`
	NotifyOnUpload    bool    `json:"notify_on_upload"`
	MaxFileSizeMB     int     `json:"max_file_size_mb"`
	MaxTotalMB        *int    `json:"max_total_mb,omitempty"`
	UploadsCount      int     `json:"uploads_count"`
	ScrubbedCount     int     `json:"scrubbed_count"`
	ExpiresAt         *string `json:"expires_at,omitempty"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
}

// DropFile represents a file received via an Upload Drop.
type DropFile struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Size              int64  `json:"size"`
	ContentType       string `json:"content_type"`
	ClientEncrypted   bool   `json:"client_encrypted"`
	BurnAfterDownload bool   `json:"burn_after_download"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
}

// CreateDropRequest holds options for POST /api/v1/drops.
type CreateDropRequest struct {
	Title             string `json:"title"`
	DirectoryID       string `json:"directory_id,omitempty"`
	CreateSubfolder   *bool  `json:"create_subfolder,omitempty"`
	SubfolderName     string `json:"subfolder_name,omitempty"`
	ExpiresIn         string `json:"expires_in,omitempty"`
	ExpiresInHours    string `json:"expires_in_hours,omitempty"`
	MaxFileSizeMB     int    `json:"max_file_size_mb,omitempty"`
	MaxTotalMB        int    `json:"max_total_mb,omitempty"`
	Password          string `json:"password,omitempty"`
	SingleUse         bool   `json:"single_use,omitempty"`
	RequireEncryption bool   `json:"require_encryption,omitempty"`
	NotifyOnUpload    *bool  `json:"notify_on_upload,omitempty"`
}

// UpdateDropRequest holds options for PATCH /api/v1/drops/:id.
type UpdateDropRequest struct {
	Title             string `json:"title,omitempty"`
	DirectoryID       string `json:"directory_id,omitempty"`
	CreateSubfolder   *bool  `json:"create_subfolder,omitempty"`
	SubfolderName     string `json:"subfolder_name,omitempty"`
	ExpiresIn         string `json:"expires_in,omitempty"`
	ExpiresInHours    string `json:"expires_in_hours,omitempty"`
	MaxFileSizeMB     int    `json:"max_file_size_mb,omitempty"`
	MaxTotalMB        *int   `json:"max_total_mb,omitempty"`
	Password          string `json:"password,omitempty"`
	ClearPassword     bool   `json:"clear_password,omitempty"`
	SingleUse         *bool  `json:"single_use,omitempty"`
	RequireEncryption *bool  `json:"require_encryption,omitempty"`
	NotifyOnUpload    *bool  `json:"notify_on_upload,omitempty"`
	Active            *bool  `json:"active,omitempty"`
}

// DropUploadResult represents the JSON response from POST /u/:code/upload.
type DropUploadResult struct {
	Status     string `json:"status"`
	Name       string `json:"name,omitempty"`
	Size       int64  `json:"size"`
	Closed     bool   `json:"closed"`
	Encrypted  bool   `json:"encrypted"`
	Passphrase string `json:"passphrase,omitempty"`
}

func extractAPIError(body []byte, statusCode int) error {
	var parsed struct {
		Error  string   `json:"error"`
		Errors []string `json:"errors"`
	}
	if json.Unmarshal(body, &parsed) == nil {
		if parsed.Error != "" {
			return fmt.Errorf("%s (HTTP %d)", parsed.Error, statusCode)
		}
		if len(parsed.Errors) > 0 {
			return fmt.Errorf("%s (HTTP %d)", strings.Join(parsed.Errors, "; "), statusCode)
		}
	}
	return fmt.Errorf("unexpected status %d: %s", statusCode, truncateBody(body, 250))
}

// ListDrops returns all Upload Drops for the authenticated user.
func (c *Client) ListDrops() ([]Drop, error) {
	resp, err := c.do("GET", "/api/v1/drops", nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		Drops []Drop `json:"drops"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return wrapper.Drops, nil
}

// GetDrop fetches a single Upload Drop by UUID or short code along with received files.
func (c *Client) GetDrop(idOrCode string) (*Drop, []DropFile, error) {
	path := fmt.Sprintf("/api/v1/drops/%s", url.PathEscape(strings.TrimSpace(idOrCode)))
	resp, err := c.do("GET", path, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		Drop  Drop       `json:"drop"`
		Files []DropFile `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.Drop, wrapper.Files, nil
}

// CreateDrop creates a new Upload Drop via POST /api/v1/drops.
func (c *Client) CreateDrop(req CreateDropRequest) (*Drop, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	resp, err := c.do("POST", "/api/v1/drops", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		Drop Drop `json:"drop"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.Drop, nil
}

// UpdateDrop updates an existing Upload Drop via PATCH /api/v1/drops/:id.
func (c *Client) UpdateDrop(idOrCode string, req UpdateDropRequest) (*Drop, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	path := fmt.Sprintf("/api/v1/drops/%s", url.PathEscape(strings.TrimSpace(idOrCode)))
	resp, err := c.do("PATCH", path, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		Drop Drop `json:"drop"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.Drop, nil
}

// ToggleDrop pauses, resumes, or reopens a drop via PATCH /api/v1/drops/:id/toggle.
func (c *Client) ToggleDrop(idOrCode string) (*Drop, error) {
	path := fmt.Sprintf("/api/v1/drops/%s/toggle", url.PathEscape(strings.TrimSpace(idOrCode)))
	resp, err := c.do("PATCH", path, nil)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		Drop Drop `json:"drop"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.Drop, nil
}

// DeleteDrop deletes an Upload Drop via DELETE /api/v1/drops/:id.
func (c *Client) DeleteDrop(idOrCode string) error {
	path := fmt.Sprintf("/api/v1/drops/%s", url.PathEscape(strings.TrimSpace(idOrCode)))
	resp, err := c.do("DELETE", path, nil)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		body, _ := io.ReadAll(resp.Body)
		return extractAPIError(body, resp.StatusCode)
	}
	return nil
}

// ResolveDropUploadURL turns a bare drop code ("ab12cd34") or a full drop URL
// ("https://izerop.com/u/ab12cd34" or ".../u/ab12cd34/upload") into the upload endpoint URL.
func ResolveDropUploadURL(baseURL, codeOrURL string) (string, error) {
	raw := strings.TrimSpace(codeOrURL)
	if raw == "" {
		return "", fmt.Errorf("drop code or URL is required")
	}

	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return "", fmt.Errorf("invalid drop URL: %s", codeOrURL)
		}
		p := strings.TrimRight(u.Path, "/")
		if strings.HasSuffix(p, "/upload") {
			u.Path = p
		} else if strings.HasPrefix(p, "/u/") && len(p) > 3 {
			u.Path = p + "/upload"
		} else {
			return "", fmt.Errorf("drop URL must look like https://host/u/<code>: %s", codeOrURL)
		}
		u.RawQuery = ""
		u.Fragment = ""
		return u.String(), nil
	}

	code := strings.TrimPrefix(strings.TrimPrefix(raw, "/"), "u/")
	code = strings.TrimSuffix(strings.TrimRight(code, "/"), "/upload")
	if code == "" || strings.Contains(code, "/") {
		return "", fmt.Errorf("invalid drop code: %s", codeOrURL)
	}

	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://izerop.com"
	}
	return fmt.Sprintf("%s/u/%s/upload", base, url.PathEscape(code)), nil
}

// UploadToDrop uploads a local file to a public Upload Drop (/u/:code/upload) without requiring auth.
// Automatically switches to 5 MB chunked uploads for files larger than 8 MB.
func (c *Client) UploadToDrop(codeOrURL, filePath, filename, password string, clientEncrypted bool) (*DropUploadResult, error) {
	baseURL := ""
	var httpClient *http.Client
	if c != nil {
		baseURL = c.BaseURL
		httpClient = c.HTTPClient
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Minute}
	}

	uploadURL, err := ResolveDropUploadURL(baseURL, codeOrURL)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("cannot open file: %w", err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("cannot stat file: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory, not a file: %s", filePath)
	}

	remoteName := strings.TrimSpace(filename)
	if remoteName == "" {
		remoteName = filepath.Base(filePath)
	}
	contentType := mime.TypeByExtension(filepath.Ext(remoteName))
	if clientEncrypted {
		contentType = "application/octet-stream"
	} else if contentType == "" {
		contentType = "application/octet-stream"
	}

	uploadID := newUUIDv4()
	batchID := newUUIDv4()
	totalSize := info.Size()

	// Single-request upload for files <= 8 MB
	if totalSize <= dropDirectMaxBytes {
		return postDropPart(httpClient, uploadURL, remoteName, contentType, f, map[string]string{
			"filename":         remoteName,
			"content_type":     contentType,
			"upload_id":        uploadID,
			"batch_id":         batchID,
			"is_final_file":    "1",
			"password":         password,
			"client_encrypted": boolToFlag(clientEncrypted),
		})
	}

	// Chunked upload (5 MB chunks) for large files up to 500 MB
	chunkTotal := int((totalSize + dropChunkSizeBytes - 1) / dropChunkSizeBytes)
	buf := make([]byte, dropChunkSizeBytes)
	var lastResult *DropUploadResult
	for idx := 0; idx < chunkTotal; idx++ {
		n, readErr := io.ReadFull(f, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return nil, fmt.Errorf("failed reading chunk %d: %w", idx, readErr)
		}
		if n == 0 {
			break
		}
		res, err := postDropPart(httpClient, uploadURL, remoteName, contentType, bytes.NewReader(buf[:n]), map[string]string{
			"filename":         remoteName,
			"content_type":     contentType,
			"upload_id":        uploadID,
			"batch_id":         batchID,
			"chunk_index":      strconv.Itoa(idx),
			"chunk_total":      strconv.Itoa(chunkTotal),
			"total_size":       strconv.FormatInt(totalSize, 10),
			"is_final_file":    "1",
			"password":         password,
			"client_encrypted": boolToFlag(clientEncrypted),
		})
		if err != nil {
			return nil, err
		}
		lastResult = res
	}
	if lastResult == nil {
		return nil, fmt.Errorf("upload produced no response")
	}
	return lastResult, nil
}

func postDropPart(httpClient *http.Client, uploadURL, remoteName, _ string, payload io.Reader, fields map[string]string) (*DropUploadResult, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	for k, v := range fields {
		if v == "" {
			continue
		}
		if err := writer.WriteField(k, v); err != nil {
			return nil, err
		}
	}

	part, err := writer.CreateFormFile("file", remoteName)
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(part, payload); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}

	req, err := http.NewRequest("POST", uploadURL, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Accept", "application/json")

	// Allow generous timeout for large chunk uploads.
	uploadClient := &http.Client{
		Transport: httpClient.Transport,
		Timeout:   5 * time.Minute,
	}
	resp, err := uploadClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("drop upload request failed: %w", err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return nil, extractAPIError(respBytes, resp.StatusCode)
	}

	var result DropUploadResult
	if err := json.Unmarshal(respBytes, &result); err != nil {
		return nil, fmt.Errorf("could not decode drop upload response: %w", err)
	}
	return &result, nil
}

func boolToFlag(b bool) string {
	if b {
		return "1"
	}
	return ""
}

func newUUIDv4() string {
	b := make([]byte, 16)
	_, _ = io.ReadFull(rand.Reader, b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
