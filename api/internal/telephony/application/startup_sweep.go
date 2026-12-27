package application

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"atsap-api/internal/telephony/ports"
)

// The prefixes of the engine resources this app creates or names
// (LLD-01 §5, §23.1): participant legs atsa-part-, snoop legs
// atsa-snoop-, bridges atsa-m/k/s/q/d-, and queue offer legs acdo-.
// LLD-10's AI tap resources (aitap-, aixm-, aitapbr-) are LLD-10's to
// sweep and are never touched here.
const (
	appResourcePrefix = "atsa-"
	appOfferLegPrefix = offerLegPrefix
)

var foreignChannelPrefixes = []string{"aitap-", "aixm-", "aitapbr-"}

// StartupSweepConfig bounds the startup sweep. AppName is the app's
// Stasis application: a channel in it (an inbound caller) is the app's
// even without an app prefix. Listing is tried Attempts times, Backoff
// apart, so an unreachable engine never blocks startup for long.
type StartupSweepConfig struct {
	AppName  string
	Attempts int
	Backoff  time.Duration
}

// StartupSweepResult counts what the sweep did. Listed is false when the
// engine could not be listed within the attempts (nothing was swept).
type StartupSweepResult struct {
	Listed           bool
	ChannelsHungUp   int
	BridgesDestroyed int
	Failures         int
}

// SweepEngineAtStartup is LLD-01 §22 "App restarted, engine alive" while
// FL-04 does not re-adopt (today's accepted limitation): before the app
// takes any ARI event, it hangs up every channel it owns and destroys
// every bridge it named, so nothing it left behind rings on or waits on
// unserved. The calls are then gone, so the durable rows that name them
// close as lost when their owners recover (a queue entry through the
// queue dispatcher's recovery). Each failed step is logged and counted;
// the sweep never fails startup.
func SweepEngineAtStartup(ctx context.Context, gw ports.EngineSweepGateway, cfg StartupSweepConfig, logger *slog.Logger) StartupSweepResult {
	var res StartupSweepResult
	channels, bridges, err := listEngine(ctx, gw, cfg)
	if err != nil {
		logger.Warn("telephony: startup sweep could not list the engine; nothing swept", "error", err)
		return res
	}
	res.Listed = true
	for _, ch := range channels {
		if !OwnedChannel(ch, cfg.AppName) {
			continue
		}
		if err := gw.HangupChannel(ctx, ch.ID); err != nil {
			res.Failures++
			logger.Warn("telephony: startup sweep could not hang up a channel", "channel", string(ch.ID), "error", err)
			continue
		}
		res.ChannelsHungUp++
	}
	for _, b := range bridges {
		if !OwnedBridge(b) {
			continue
		}
		if err := gw.DestroyBridge(ctx, b); err != nil {
			res.Failures++
			logger.Warn("telephony: startup sweep could not destroy a bridge", "bridge", string(b), "error", err)
			continue
		}
		res.BridgesDestroyed++
	}
	logger.Info("telephony: startup sweep done", "reason", "app_restart",
		"channels_hung_up", res.ChannelsHungUp, "bridges_destroyed", res.BridgesDestroyed, "failures", res.Failures)
	return res
}

// listEngine lists the engine's channels and bridges, retrying up to
// cfg.Attempts times while ctx lives.
func listEngine(ctx context.Context, gw ports.EngineSweepGateway, cfg StartupSweepConfig) ([]ports.EngineChannel, []ports.BridgeID, error) {
	attempts := max(cfg.Attempts, 1)
	var lastErr error
	for i := range attempts {
		if i > 0 {
			t := time.NewTimer(cfg.Backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return nil, nil, fmt.Errorf("%w (last: %w)", ctx.Err(), lastErr)
			case <-t.C:
			}
		}
		channels, err := gw.ListChannels(ctx)
		if err == nil {
			var bridges []ports.BridgeID
			if bridges, err = gw.ListBridges(ctx); err == nil {
				return channels, bridges, nil
			}
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, nil, fmt.Errorf("after %d attempts: %w", attempts, lastErr)
}

// OwnedChannel reports whether the app owns ch: it carries an app prefix,
// or it is in the app's Stasis application, and it is not one of
// LLD-10's AI tap channels.
func OwnedChannel(ch ports.EngineChannel, appName string) bool {
	id := string(ch.ID)
	for _, p := range foreignChannelPrefixes {
		if strings.HasPrefix(id, p) {
			return false
		}
	}
	if strings.HasPrefix(id, appResourcePrefix) || strings.HasPrefix(id, appOfferLegPrefix) {
		return true
	}
	return appName != "" && ch.StasisApp == appName
}

// OwnedBridge reports whether the app named bridge id (atsa-…).
func OwnedBridge(id ports.BridgeID) bool {
	return strings.HasPrefix(string(id), appResourcePrefix)
}
