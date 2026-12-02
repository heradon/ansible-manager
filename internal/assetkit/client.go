// Package assetkit is a small client for the AssetKit REST API.
package assetkit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Identifier struct {
	ID         string `json:"id"`
	Source     string `json:"source"`
	ExternalID string `json:"external_id"`
	CreatedAt  string `json:"created_at"`
}

type Asset struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	AssetType           string         `json:"asset_type"`
	AssetTypeName       string         `json:"asset_type_name"`
	Description         string         `json:"description"`
	Status              string         `json:"status"`
	Tags                []string       `json:"tags"`
	Fields              map[string]any `json:"fields"`
	ExternalIdentifiers []Identifier   `json:"external_identifiers"`
	CreatedAt           string         `json:"created_at"`
	UpdatedAt           string         `json:"updated_at"`
	LastInventoryAt     *string        `json:"last_inventory_at"`
	InventorySource     *string        `json:"inventory_source"`
}

type AssetPage struct {
	Items   []Asset `json:"items"`
	Total   int     `json:"total"`
	Page    int     `json:"page"`
	PerPage int     `json:"per_page"`
	Pages   int     `json:"pages"`
}

type APIError struct {
	Status  int
	Code    string
	Message string
	Details any
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("AssetKit returned HTTP %d", e.Status)
}

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func New(baseURL, token string) (*Client, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, errors.New("AssetKit URL must be an absolute http(s) URL")
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("AssetKit URL must not contain a query or fragment")
	}
	return &Client{BaseURL: baseURL, Token: token, HTTP: &http.Client{Timeout: 30 * time.Second}}, nil
}

func (c *Client) Ping(ctx context.Context) (map[string]any, error) {
	var result map[string]any
	if err := c.do(ctx, http.MethodGet, "/api/v1/auth/me", nil, &result); err != nil {
		return nil, err
	}
	return result, nil
}

func (c *Client) ListAssets(ctx context.Context) ([]Asset, error) {
	assets := []Asset{}
	for page := 1; ; page++ {
		var response AssetPage
		path := fmt.Sprintf("/api/v1/assets?per_page=200&page=%d", page)
		if err := c.do(ctx, http.MethodGet, path, nil, &response); err != nil {
			return nil, err
		}
		assets = append(assets, response.Items...)
		if page >= response.Pages || response.Pages == 0 {
			break
		}
		if page > 500 {
			return nil, errors.New("AssetKit returned too many pages")
		}
	}
	return assets, nil
}

func (c *Client) GetAsset(ctx context.Context, id string) (Asset, error) {
	var asset Asset
	err := c.do(ctx, http.MethodGet, "/api/v1/assets/"+url.PathEscape(id), nil, &asset)
	return asset, err
}

func (c *Client) AddIdentifier(ctx context.Context, assetID, source, externalID string) error {
	body := map[string]any{"source": source, "external_id": externalID}
	return c.do(ctx, http.MethodPost, "/api/v1/assets/"+url.PathEscape(assetID)+"/identifiers", body, nil)
}

// UpsertFields updates an asset by its external identifier. AssetKit marks the
// asset as externally inventoried and updates last_inventory_at for such writes.
func (c *Client) UpsertFields(ctx context.Context, source, externalID string, fields map[string]any) (Asset, error) {
	body := map[string]any{"source": source, "external_id": externalID, "fields": fields}
	var asset Asset
	err := c.do(ctx, http.MethodPost, "/api/v1/assets/upsert", body, &asset)
	return asset, err
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "ansible-manager/0.1")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		apiErr := &APIError{Status: resp.StatusCode}
		var envelope struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Details any    `json:"details"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			apiErr.Code = envelope.Error.Code
			apiErr.Message = envelope.Error.Message
			apiErr.Details = envelope.Error.Details
		}
		if apiErr.Message == "" {
			apiErr.Message = strings.TrimSpace(string(raw))
		}
		return apiErr
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode AssetKit response: %w", err)
		}
	}
	return nil
}

// Enabled reports whether the asset has the ansible_enabled boolean field set.
func Enabled(asset Asset) bool {
	if asset.Fields == nil {
		return false
	}
	switch value := asset.Fields["ansible_enabled"].(type) {
	case bool:
		return value
	case string:
		return strings.EqualFold(value, "true") || value == "1"
	case float64:
		return value != 0
	default:
		return false
	}
}

func AssetIP(asset Asset) string {
	if asset.Fields == nil {
		return ""
	}
	if value, ok := asset.Fields["ip_address"].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}
