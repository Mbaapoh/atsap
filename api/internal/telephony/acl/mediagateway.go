package acl

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

// MediaGatewayAdapter implements ports.MediaGateway against a real
// *ari.Client — the only place in the module that translates between
// port-level types (ports.ChannelRef, ports.BridgeID) and raw ARI calls
// (docs/hld/01-architecture.md §1.2 rule 3).
type MediaGatewayAdapter struct {
	ari *ari.Client
}

var _ ports.MediaGateway = (*MediaGatewayAdapter)(nil)

// NewMediaGatewayAdapter returns an adapter backed by ariClient.
func NewMediaGatewayAdapter(ariClient *ari.Client) *MediaGatewayAdapter {
	return &MediaGatewayAdapter{ari: ariClient}
}

func (a *MediaGatewayAdapter) Originate(ctx context.Context, req ports.OriginateRequest) (ports.ChannelRef, error) {
	id, err := a.ari.Originate(ctx, ari.OriginateRequest{
		Endpoint:       req.EndpointURI,
		CallerID:       req.CallerID,
		ChannelID:      req.ChannelID,
		Variables:      req.Variables,
		TimeoutSeconds: req.TimeoutSeconds,
	})
	if err != nil {
		return "", fmt.Errorf("acl: originate: %w", err)
	}
	return ports.ChannelRef(id), nil
}

func (a *MediaGatewayAdapter) CreateBridge(ctx context.Context, bridgeType string) (ports.BridgeID, error) {
	id, err := a.ari.CreateBridge(ctx, bridgeType)
	if err != nil {
		return "", fmt.Errorf("acl: create bridge: %w", err)
	}
	return ports.BridgeID(id), nil
}

func (a *MediaGatewayAdapter) AddChannelToBridge(ctx context.Context, bridgeID ports.BridgeID, channelRef ports.ChannelRef) error {
	if err := a.ari.AddChannelToBridge(ctx, string(bridgeID), string(channelRef)); err != nil {
		return fmt.Errorf("acl: add channel to bridge: %w", err)
	}
	return nil
}

func (a *MediaGatewayAdapter) DestroyBridge(ctx context.Context, bridgeID ports.BridgeID) error {
	if err := a.ari.DestroyBridge(ctx, string(bridgeID)); err != nil {
		return fmt.Errorf("acl: destroy bridge: %w", err)
	}
	return nil
}

func (a *MediaGatewayAdapter) StartPlayback(ctx context.Context, channelRef ports.ChannelRef, mediaURIs ...string) (string, error) {
	id, err := a.ari.Play(ctx, string(channelRef), mediaURIs...)
	if err != nil {
		return "", fmt.Errorf("acl: start playback: %w", err)
	}
	return id, nil
}

func (a *MediaGatewayAdapter) StopPlayback(ctx context.Context, channelRef ports.ChannelRef, playbackID string) error {
	if err := a.ari.StopPlayback(ctx, string(channelRef), playbackID); err != nil {
		return fmt.Errorf("acl: stop playback: %w", err)
	}
	return nil
}

// StartSnoop is not implemented in this change — ai-pipeline (LLD-10) is
// its first caller (LLD-01 §4.2).
func (a *MediaGatewayAdapter) StartSnoop(context.Context, ports.ChannelRef, ports.SnoopRequest) (ports.SnoopRef, error) {
	return "", errors.New("acl: StartSnoop not implemented in this change")
}

func (a *MediaGatewayAdapter) DestroyChannel(ctx context.Context, channelRef ports.ChannelRef) error {
	if err := a.ari.HangupChannel(ctx, string(channelRef), "normal"); err != nil {
		return fmt.Errorf("acl: destroy channel: %w", err)
	}
	return nil
}

func (a *MediaGatewayAdapter) RingChannel(ctx context.Context, channelRef ports.ChannelRef) error {
	if err := a.ari.RingChannel(ctx, string(channelRef)); err != nil {
		return fmt.Errorf("acl: ring channel: %w", err)
	}
	return nil
}

func (a *MediaGatewayAdapter) AnswerChannel(ctx context.Context, channelRef ports.ChannelRef) error {
	if err := a.ari.AnswerChannel(ctx, string(channelRef)); err != nil {
		return fmt.Errorf("acl: answer channel: %w", err)
	}
	return nil
}

// RejectChannel refuses an arriving channel at the SIP edge. The cause
// maps to the ARI hangup reason that produces the standard response
// (PRD §12.4): unallocated → 404, congestion → 503, rejected → 403,
// no_answer → 480 (a destination that could not be reached), busy →
// 486 (a full queue). A
// plain 503 ships for congestion: Asterisk 22.11.0 cannot emit
// Retry-After on an unanswered inbound channel (recorded gap, design
// D8). Refusing with RefusalNone is a programming error, not silence.
func (a *MediaGatewayAdapter) RejectChannel(ctx context.Context, channelRef ports.ChannelRef, cause ports.RefusalCause) error {
	reason, ok := map[ports.RefusalCause]string{
		ports.RefusalNotFound:    "unallocated",
		ports.RefusalUnavailable: "congestion",
		ports.RefusalForbidden:   "rejected",
		ports.RefusalUnreachable: "no_answer",
		ports.RefusalBusy:        "busy",
	}[cause]
	if !ok {
		return fmt.Errorf("acl: reject channel: refusing with cause %q refuses nothing", cause)
	}
	if err := a.ari.HangupChannel(ctx, string(channelRef), reason); err != nil {
		return fmt.Errorf("acl: reject channel: %w", err)
	}
	return nil
}

// CreateBridgeWithID creates a bridge under a caller-chosen id (a queue's
// holding bridge, pbx-queues design D4).
func (a *MediaGatewayAdapter) CreateBridgeWithID(ctx context.Context, bridgeID ports.BridgeID, bridgeType string) error {
	if err := a.ari.CreateBridgeWithID(ctx, string(bridgeID), bridgeType); err != nil {
		return fmt.Errorf("acl: create bridge with id: %w", err)
	}
	return nil
}

// RemoveChannelFromBridge takes a channel out of a bridge.
func (a *MediaGatewayAdapter) RemoveChannelFromBridge(ctx context.Context, bridgeID ports.BridgeID, channelRef ports.ChannelRef) error {
	if err := a.ari.RemoveChannelFromBridge(ctx, string(bridgeID), string(channelRef)); err != nil {
		return fmt.Errorf("acl: remove channel from bridge: %w", err)
	}
	return nil
}

// StartBridgeMOH plays music on hold to a bridge.
func (a *MediaGatewayAdapter) StartBridgeMOH(ctx context.Context, bridgeID ports.BridgeID, class string) error {
	if err := a.ari.StartBridgeMOH(ctx, string(bridgeID), class); err != nil {
		return fmt.Errorf("acl: start bridge moh: %w", err)
	}
	return nil
}

// StopBridgeMOH stops a bridge's music on hold.
func (a *MediaGatewayAdapter) StopBridgeMOH(ctx context.Context, bridgeID ports.BridgeID) error {
	if err := a.ari.StopBridgeMOH(ctx, string(bridgeID)); err != nil {
		return fmt.Errorf("acl: stop bridge moh: %w", err)
	}
	return nil
}

// OriginateWithID places a leg under the request's explicit channel id.
// ARI answers 409 while a channel with that id lives (SPIKE-Q3), which is
// ports.ErrOfferExists: the leg is already out.
func (a *MediaGatewayAdapter) OriginateWithID(ctx context.Context, req ports.OriginateRequest) (ports.ChannelRef, error) {
	if req.ChannelID == "" {
		return "", errors.New("acl: originate with id: the channel id is required")
	}
	ref, err := a.Originate(ctx, req)
	var status *ari.StatusError
	if errors.As(err, &status) && status.Code == http.StatusConflict {
		return "", fmt.Errorf("acl: originate %s: %w", req.ChannelID, ports.ErrOfferExists)
	}
	return ref, err
}

// SetChannelVariable sets a variable on a live channel (a queued caller's
// ATSA_QUEUE_ENTRY, LLD-01 §23.1).
func (a *MediaGatewayAdapter) SetChannelVariable(ctx context.Context, channelRef ports.ChannelRef, name, value string) error {
	if err := a.ari.SetChannelVariable(ctx, string(channelRef), name, value); err != nil {
		return fmt.Errorf("acl: set channel variable %s: %w", name, err)
	}
	return nil
}

// StartRecording starts recording channelRef to the engine spool
// (pbx-voicemail design D4).
func (a *MediaGatewayAdapter) StartRecording(ctx context.Context, channelRef ports.ChannelRef, req ports.RecordRequest) error {
	if err := a.ari.RecordChannel(ctx, string(channelRef), ari.RecordRequest{
		Name:               req.Name,
		Format:             req.Format,
		MaxDurationSeconds: req.MaxDurationSeconds,
		MaxSilenceSeconds:  req.MaxSilenceSeconds,
		TerminateOn:        req.TerminateOn,
		IfExists:           req.IfExists,
		Beep:               req.Beep,
	}); err != nil {
		return fmt.Errorf("acl: start recording: %w", err)
	}
	return nil
}
