// Package ari implements a minimal client for the Asterisk REST Interface
// (ARI): REST calls for call/channel/bridge control, plus a WebSocket
// event stream for the Stasis application.
package ari

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// Client is a REST client bound to one ARI base URL and credential pair.
type Client struct {
	baseURL  string
	username string
	password string
	appName  string
	http     *http.Client

	// The event stream's state, for readiness (D-73): connected while a
	// websocket is up; replaced once the engine has handed this client's
	// Stasis application to another connection, which is permanent.
	connected atomic.Bool
	replaced  atomic.Bool
}

// Timeouts for the REST side of ARI.
//
// Every value here exists because the zero value is wrong. `&http.Client{}`
// has NO timeout: a request to an Asterisk that accepts the connection and
// then never answers blocks until its context expires, and in this process
// that context is the lifetime of the application. A stalled engine would
// therefore stall call setup indefinitely rather than failing it.
//
// That is not hypothetical — it is what happened on 2026-09-09. Asterisk
// stopped answering, and callers hung instead of erroring, including a
// test whose own 10-second deadline could not fire because it was blocked
// inside Do.
const (
	// requestTimeout bounds a whole REST call: dial, write, response,
	// body. Generous for a local engine; ARI operations are small and fast,
	// and anything approaching this is a fault rather than slowness.
	requestTimeout = 10 * time.Second

	// dialTimeout bounds establishing the TCP connection alone, so an
	// unreachable engine fails fast rather than consuming the whole
	// request budget.
	dialTimeout = 3 * time.Second

	// responseHeaderTimeout bounds the wait between sending a request and
	// the first response byte. This is the one that catches "connection
	// accepted, nothing written" — the exact failure mode observed —
	// earlier and more specifically than requestTimeout would.
	responseHeaderTimeout = 5 * time.Second

	// idleConnTimeout keeps pooled connections from outliving the
	// engine's own idea of them. Asterisk's HTTP server has a finite
	// session pool, so holding idle sockets open indefinitely is a way
	// to exhaust it from the client side.
	idleConnTimeout = 30 * time.Second

	// maxIdleConnsPerHost raises Go's default of 2. Every ARI call goes
	// to one host, so with the default the client repeatedly discards and
	// re-establishes connections under concurrent call setup — churn the
	// engine pays for in sessions.
	maxIdleConnsPerHost = 16
)

// New creates an ARI REST client. baseURL is the ARI root, e.g.
// "http://asterisk:8088/ari".
func New(baseURL, username, password, appName string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		username: username,
		password: password,
		appName:  appName,
		http:     newHTTPClient(),
	}
}

// newHTTPClient returns the HTTP client every ARI REST call uses.
//
// It clones http.DefaultTransport rather than building one from scratch,
// so the settings not named here — proxy handling, HTTP/2, TLS defaults —
// stay whatever the standard library considers correct, and only the
// values this client actually needs to differ on are overridden.
func newHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: dialTimeout}).DialContext
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	transport.IdleConnTimeout = idleConnTimeout
	transport.MaxIdleConnsPerHost = maxIdleConnsPerHost

	return &http.Client{
		Timeout:   requestTimeout,
		Transport: transport,
	}
}

// AppName returns the Stasis application name this client's dialplan
// entries should route into, and that the event WebSocket subscribes to.
func (c *Client) AppName() string {
	return c.appName
}

// AnswerChannel answers an inbound channel that is in the Stasis app.
func (c *Client) AnswerChannel(ctx context.Context, channelID string) error {
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/answer", channelID), nil)
	return err
}

// RingChannel sends ringing (SIP 180) on a channel in the Stasis app,
// used for an arriving caller while the destination leg is set up.
func (c *Client) RingChannel(ctx context.Context, channelID string) error {
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/ring", channelID), nil)
	return err
}

// HangupChannel terminates a channel, optionally with a reason
// (e.g. "normal", "busy", "congestion").
func (c *Client) HangupChannel(ctx context.Context, channelID, reason string) error {
	q := url.Values{}
	if reason != "" {
		q.Set("reason", reason)
	}
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/channels/%s?%s", channelID, q.Encode()), nil)
	return err
}

// Play starts media playback (e.g. "sound:hello-world") on a channel and
// returns the playback ID. Several media are one playback, played in order
// under one ID; ARI reads them as one comma-separated media value.
func (c *Client) Play(ctx context.Context, channelID string, media ...string) (string, error) {
	if len(media) == 0 {
		return "", errors.New("ari: play needs at least one media URI")
	}
	q := url.Values{}
	q.Set("media", strings.Join(media, ","))
	body, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/play?%s", channelID, q.Encode()), nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("ari: decode play response: %w", err)
	}
	return resp.ID, nil
}

// OriginateRequest carries what's needed to place one outbound leg.
// Endpoint is e.g. "PJSIP/1000". ChannelID and Variables implement the
// D-19 correlation strategy: supplying our own channel ID and a custom
// variable at origination time makes correlating a later ARI event back
// to the right Participant exact rather than a guess under concurrency
// (docs/hld/01-architecture.md §2.1).
type OriginateRequest struct {
	Endpoint  string
	CallerID  string
	ChannelID string
	Variables map[string]string
	// TimeoutSeconds bounds how long Asterisk alerts before giving up
	// (PRD §11.1 Presenting). Zero means Asterisk's own default.
	TimeoutSeconds int
}

// Originate places an outbound call and puts it into this client's
// Stasis app once answered.
func (c *Client) Originate(ctx context.Context, req OriginateRequest) (string, error) {
	q := url.Values{}
	q.Set("endpoint", req.Endpoint)
	q.Set("app", c.appName)
	if req.CallerID != "" {
		q.Set("callerId", req.CallerID)
	}
	if req.ChannelID != "" {
		q.Set("channelId", req.ChannelID)
	}
	if req.TimeoutSeconds > 0 {
		q.Set("timeout", strconv.Itoa(req.TimeoutSeconds))
	}

	var payload io.Reader
	if len(req.Variables) > 0 {
		encoded, err := json.Marshal(struct {
			Variables map[string]string `json:"variables"`
		}{Variables: req.Variables})
		if err != nil {
			return "", fmt.Errorf("ari: encode originate variables: %w", err)
		}
		payload = bytes.NewReader(encoded)
	}

	body, err := c.do(ctx, http.MethodPost, "/channels?"+q.Encode(), payload)
	if err != nil {
		return "", err
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("ari: decode originate response: %w", err)
	}
	return resp.ID, nil
}

// CreateBridge creates a mixing bridge of the given type (e.g. "mixing")
// and returns its ID.
func (c *Client) CreateBridge(ctx context.Context, bridgeType string) (string, error) {
	q := url.Values{}
	if bridgeType != "" {
		q.Set("type", bridgeType)
	}
	body, err := c.do(ctx, http.MethodPost, "/bridges?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("ari: decode create bridge response: %w", err)
	}
	return resp.ID, nil
}

// AddChannelToBridge adds channelID to bridgeID.
func (c *Client) AddChannelToBridge(ctx context.Context, bridgeID, channelID string) error {
	q := url.Values{}
	q.Set("channel", channelID)
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/bridges/%s/addChannel?%s", bridgeID, q.Encode()), nil)
	return err
}

// CreateBridgeWithID creates a bridge under the caller-chosen id (a
// queue's holding bridge, atsa-q-<entry>), so it can be found by name.
func (c *Client) CreateBridgeWithID(ctx context.Context, bridgeID, bridgeType string) error {
	q := url.Values{}
	q.Set("bridgeId", bridgeID)
	if bridgeType != "" {
		q.Set("type", bridgeType)
	}
	_, err := c.do(ctx, http.MethodPost, "/bridges?"+q.Encode(), nil)
	return err
}

// RemoveChannelFromBridge takes channelID out of bridgeID.
func (c *Client) RemoveChannelFromBridge(ctx context.Context, bridgeID, channelID string) error {
	q := url.Values{}
	q.Set("channel", channelID)
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/bridges/%s/removeChannel?%s", bridgeID, q.Encode()), nil)
	return err
}

// StartBridgeMOH plays music on hold to bridgeID; an empty class is the
// engine's default. SPIKE-Q2: bridge MOH, not channel MOH (no gap).
func (c *Client) StartBridgeMOH(ctx context.Context, bridgeID, class string) error {
	q := url.Values{}
	if class != "" {
		q.Set("mohClass", class)
	}
	path := fmt.Sprintf("/bridges/%s/moh", bridgeID)
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	_, err := c.do(ctx, http.MethodPost, path, nil)
	return err
}

// StopBridgeMOH stops bridgeID's music on hold.
func (c *Client) StopBridgeMOH(ctx context.Context, bridgeID string) error {
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/bridges/%s/moh", bridgeID), nil)
	return err
}

// DestroyBridge tears down bridgeID.
func (c *Client) DestroyBridge(ctx context.Context, bridgeID string) error {
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/bridges/%s", bridgeID), nil)
	return err
}

// StopPlayback deletes a playback started on a channel.
func (c *Client) StopPlayback(ctx context.Context, channelID, playbackID string) error {
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/channels/%s/play/%s", channelID, url.PathEscape(playbackID)), nil)
	return err
}

// ListChannels returns the IDs of every channel currently known to
// Asterisk, used by callers that need to find a channel by its
// correlation variable rather than by an ID they already hold.
func (c *Client) ListChannels(ctx context.Context) ([]string, error) {
	body, err := c.do(ctx, http.MethodGet, "/channels", nil)
	if err != nil {
		return nil, err
	}
	var resp []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("ari: decode list channels response: %w", err)
	}
	ids := make([]string, len(resp))
	for i, ch := range resp {
		ids[i] = ch.ID
	}
	return ids, nil
}

// GetChannelVariable reads a channel variable, used to re-derive
// correlation after a brief ARI WebSocket reconnect
// (docs/hld/01-architecture.md §2.1).
func (c *Client) GetChannelVariable(ctx context.Context, channelID, name string) (string, error) {
	q := url.Values{}
	q.Set("variable", name)
	body, err := c.do(ctx, http.MethodGet, fmt.Sprintf("/channels/%s/variable?%s", channelID, q.Encode()), nil)
	if err != nil {
		return "", err
	}
	var resp struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("ari: decode get channel variable response: %w", err)
	}
	return resp.Value, nil
}

// SetChannelVariable sets a channel variable, used to make a fresh
// inbound channel self-describing for correlation
// (docs/hld/01-architecture.md §2.1).
func (c *Client) SetChannelVariable(ctx context.Context, channelID, name, value string) error {
	q := url.Values{}
	q.Set("variable", name)
	q.Set("value", value)
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/variable?%s", channelID, q.Encode()), nil)
	return err
}

// RecordRequest configures ARI POST /channels/{channelID}/record
// (pbx-voicemail design D4).
type RecordRequest struct {
	Name               string
	Format             string
	MaxDurationSeconds int
	MaxSilenceSeconds  int
	TerminateOn        string
	IfExists           string
	Beep               bool
}

// RecordChannel starts recording channelID to a stored recording in the
// engine spool. Defaults: format="wav", ifExists="fail".
func (c *Client) RecordChannel(ctx context.Context, channelID string, req RecordRequest) error {
	if req.Name == "" {
		return errors.New("ari: record needs a recording name")
	}
	format := req.Format
	if format == "" {
		format = "wav"
	}
	ifExists := req.IfExists
	if ifExists == "" {
		ifExists = "fail"
	}
	q := url.Values{}
	q.Set("name", req.Name)
	q.Set("format", format)
	q.Set("ifExists", ifExists)
	q.Set("beep", strconv.FormatBool(req.Beep))
	if req.MaxDurationSeconds > 0 {
		q.Set("maxDurationSeconds", strconv.Itoa(req.MaxDurationSeconds))
	}
	if req.MaxSilenceSeconds > 0 {
		q.Set("maxSilenceSeconds", strconv.Itoa(req.MaxSilenceSeconds))
	}
	if req.TerminateOn != "" {
		q.Set("terminateOn", req.TerminateOn)
	}
	_, err := c.do(ctx, http.MethodPost, fmt.Sprintf("/channels/%s/record?%s", channelID, q.Encode()), nil)
	return err
}

// StatusError is a non-2xx ARI response. Callers that must tell one
// status from another (409 on a reused channel id, SPIKE-Q3) read Code
// with errors.As.
type StatusError struct {
	Method string
	Path   string
	Code   int
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("ari: %s %s returned %d: %s", e.Method, e.Path, e.Code, e.Body)
}

// do performs an authenticated REST call against the ARI base URL and
// returns the raw response body. A non-2xx status is returned as a
// *StatusError including the response body for diagnostics.
func (c *Client) do(ctx context.Context, method, path string, payload io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, payload)
	if err != nil {
		return nil, fmt.Errorf("ari: build request: %w", err)
	}
	req.SetBasicAuth(c.username, c.password)
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ari: request %s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("ari: read response: %w", err)
	}
	if resp.StatusCode >= 300 {
		return nil, &StatusError{Method: method, Path: path, Code: resp.StatusCode, Body: string(bytes.TrimSpace(body))}
	}
	return body, nil
}
