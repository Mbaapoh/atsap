package acl

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"atsap-api/internal/telephony/acl/ari"
	"atsap-api/internal/telephony/ports"
)

// EngineSweepAdapter implements ports.EngineSweepGateway against ARI for
// the startup sweep (LLD-01 §22). A channel or bridge that is already
// gone (404) counts as swept.
type EngineSweepAdapter struct {
	ari *ari.Client
}

var _ ports.EngineSweepGateway = (*EngineSweepAdapter)(nil)

// NewEngineSweepAdapter returns an adapter backed by ariClient.
func NewEngineSweepAdapter(ariClient *ari.Client) *EngineSweepAdapter {
	return &EngineSweepAdapter{ari: ariClient}
}

// ListChannels lists every channel with the Stasis app it is in.
func (a *EngineSweepAdapter) ListChannels(ctx context.Context) ([]ports.EngineChannel, error) {
	chans, err := a.ari.ListChannelSummaries(ctx)
	if err != nil {
		return nil, fmt.Errorf("acl: list channels: %w", err)
	}
	out := make([]ports.EngineChannel, len(chans))
	for i, ch := range chans {
		out[i] = ports.EngineChannel{ID: ports.ChannelRef(ch.ID), StasisApp: ch.StasisApp}
	}
	return out, nil
}

// ListBridges lists every bridge.
func (a *EngineSweepAdapter) ListBridges(ctx context.Context) ([]ports.BridgeID, error) {
	ids, err := a.ari.ListBridges(ctx)
	if err != nil {
		return nil, fmt.Errorf("acl: list bridges: %w", err)
	}
	out := make([]ports.BridgeID, len(ids))
	for i, id := range ids {
		out[i] = ports.BridgeID(id)
	}
	return out, nil
}

// HangupChannel hangs channelRef up; already gone is success.
func (a *EngineSweepAdapter) HangupChannel(ctx context.Context, channelRef ports.ChannelRef) error {
	if err := a.ari.HangupChannel(ctx, string(channelRef), "normal"); err != nil && !isNotFound(err) {
		return fmt.Errorf("acl: hang up channel: %w", err)
	}
	return nil
}

// DestroyBridge destroys bridgeID; already gone is success.
func (a *EngineSweepAdapter) DestroyBridge(ctx context.Context, bridgeID ports.BridgeID) error {
	if err := a.ari.DestroyBridge(ctx, string(bridgeID)); err != nil && !isNotFound(err) {
		return fmt.Errorf("acl: destroy bridge: %w", err)
	}
	return nil
}

func isNotFound(err error) bool {
	var se *ari.StatusError
	return errors.As(err, &se) && se.Code == http.StatusNotFound
}
