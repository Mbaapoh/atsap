package ari

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

// ChannelSummary is one channel as the startup sweep needs it: its id
// and the Stasis application it is in ("" when it is in none).
type ChannelSummary struct {
	ID        string
	StasisApp string
}

// ListChannelSummaries returns every channel Asterisk knows with the
// Stasis application each is in, read from the channel's dialplan
// location (app_name "Stasis", app_data "<app>[,args]").
func (c *Client) ListChannelSummaries(ctx context.Context) ([]ChannelSummary, error) {
	body, err := c.do(ctx, http.MethodGet, "/channels", nil)
	if err != nil {
		return nil, err
	}
	var resp []struct {
		ID       string `json:"id"`
		Dialplan struct {
			AppName string `json:"app_name"`
			AppData string `json:"app_data"`
		} `json:"dialplan"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("ari: decode list channels response: %w", err)
	}
	out := make([]ChannelSummary, len(resp))
	for i, ch := range resp {
		out[i].ID = ch.ID
		if strings.EqualFold(ch.Dialplan.AppName, "Stasis") {
			app, _, _ := strings.Cut(ch.Dialplan.AppData, ",")
			out[i].StasisApp = strings.TrimSpace(app)
		}
	}
	return out, nil
}

// ListBridges returns the IDs of every bridge Asterisk knows.
func (c *Client) ListBridges(ctx context.Context) ([]string, error) {
	body, err := c.do(ctx, http.MethodGet, "/bridges", nil)
	if err != nil {
		return nil, err
	}
	var resp []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("ari: decode list bridges response: %w", err)
	}
	ids := make([]string, len(resp))
	for i, b := range resp {
		ids[i] = b.ID
	}
	return ids, nil
}
