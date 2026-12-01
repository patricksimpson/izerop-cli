package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ImportURLRequest holds options for POST /api/v1/files/import_url.
type ImportURLRequest struct {
	URL         string `json:"url"`
	DirectoryID string `json:"directory_id,omitempty"`
	Name        string `json:"name,omitempty"`
	Public      *bool  `json:"public,omitempty"`
	ExpiresIn   int    `json:"expires_in,omitempty"`
	RenderJS    bool   `json:"render_js,omitempty"`
}

// ImportURL clones a remote HTTP/HTTPS URL directly into the user's izerop account.
func (c *Client) ImportURL(reqBody ImportURLRequest) (*FileEntry, error) {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequest("POST", fmt.Sprintf("%s/api/v1/files/import_url", c.BaseURL), bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+c.Token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	if c.ClientKey != "" {
		httpReq.Header.Set("X-Client-Key", c.ClientKey)
	}

	// Allow extra time for remote server fetch + upload to S3
	client := &http.Client{Timeout: 60 * time.Second}
	if c.HTTPClient != nil && c.HTTPClient.Transport != nil {
		client.Transport = c.HTTPClient.Transport
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, extractAPIError(body, resp.StatusCode)
	}

	var wrapper struct {
		File FileEntry `json:"file"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil {
		return nil, fmt.Errorf("could not decode response: %w", err)
	}
	return &wrapper.File, nil
}
