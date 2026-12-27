package ports

import "context"

// EngineChannel is one channel the engine reports, as the startup sweep
// sees it: its id and the Stasis application it is in ("" when none).
type EngineChannel struct {
	ID        ChannelRef
	StasisApp string
}

// EngineSweepGateway is what the startup sweep needs from the engine
// (LLD-01 §22 "App restarted, engine alive", no FL-04 re-adoption): list
// what the engine holds, then hang up and destroy what the app owns.
// HangupChannel and DestroyBridge treat a resource that is already gone
// as success.
type EngineSweepGateway interface {
	ListChannels(ctx context.Context) ([]EngineChannel, error)
	ListBridges(ctx context.Context) ([]BridgeID, error)
	HangupChannel(ctx context.Context, channelRef ChannelRef) error
	DestroyBridge(ctx context.Context, bridgeID BridgeID) error
}
