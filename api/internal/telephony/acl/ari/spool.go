package ari

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// StoredRecording is one entry returned by GET /recordings/stored.
type StoredRecording struct {
	Name   string `json:"name"`
	Format string `json:"format"`
}

// OpenStoredRecording streams a stored recording file from ARI
// (GET /recordings/stored/{name}/file). Callers must close the returned
// ReadCloser. Returns the Content-Length header value or -1 if unknown.
func (c *Client) OpenStoredRecording(ctx context.Context, name string) (io.ReadCloser, int64, error) {
	if err := validateStoredRecordingName(name); err != nil {
		return nil, 0, err
	}
	path := "/recordings/stored/" + url.PathEscape(name) + "/file"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("ari: build request: %w", err)
	}
	req.SetBasicAuth(c.username, c.password)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("ari: request %s %s: %w", http.MethodGet, path, err)
	}
	if resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return nil, 0, &StatusError{
			Method: http.MethodGet,
			Path:   path,
			Code:   resp.StatusCode,
			Body:   string(bytes.TrimSpace(body)),
		}
	}
	return resp.Body, resp.ContentLength, nil
}

// DeleteStoredRecording deletes a stored recording via ARI
// (DELETE /recordings/stored/{name}).
func (c *Client) DeleteStoredRecording(ctx context.Context, name string) error {
	if err := validateStoredRecordingName(name); err != nil {
		return err
	}
	path := "/recordings/stored/" + url.PathEscape(name)
	_, err := c.do(ctx, http.MethodDelete, path, nil)
	return err
}

// ListStoredRecordings returns every stored recording ARI knows about
// (GET /recordings/stored).
func (c *Client) ListStoredRecordings(ctx context.Context) ([]StoredRecording, error) {
	body, err := c.do(ctx, http.MethodGet, "/recordings/stored", nil)
	if err != nil {
		return nil, err
	}
	var out []StoredRecording
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("ari: decode list stored recordings response: %w", err)
	}
	return out, nil
}

func validateStoredRecordingName(name string) error {
	if name == "" {
		return fmt.Errorf("ari: stored recording name is required")
	}
	if strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("ari: invalid stored recording name %q", name)
	}
	return nil
}
