package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	telephonyports "atsap-api/internal/telephony/ports"
)

// CancelStrayLeg is the reason a recovered offer leg is hung up with: no
// ringing or connected entry owns it (LLD-03 §3.3.1 item 9 (e)).
const CancelStrayLeg = "answered_elsewhere"

// offerCancel is an offer recovery cancels through QueueMedia after its
// transactions commit.
type offerCancel struct {
	offer  uuid.UUID
	reason string
}

// recoverQueue reconciles q's open entries with telephony's live calls
// when this instance acquires the queue, before its first plan (LLD-03
// §3.3.1 item 9 "Recovery", design D5; FL-04 ends calls on a restart, so
// nothing is re-adopted):
//
//   - an entry with no live call closes with end_reason lost: a waiting or
//     offered one as abandoned (ABANDON, pbx.queue_entry_abandoned, its
//     offer's agents released without a miss, the offer cancelled), a
//     connected one as completed (COMPLETECALLER,
//     pbx.queue_entry_completed, WorkEnded for its agent);
//   - a live offer leg on one of q's calls whose entry is no longer
//     offered or connected under that offer is hung up.
//
// The entries are read before the live calls, so a caller who joins
// meanwhile is never taken for lost. Each entry is its own transaction on
// the lock's connection that locks the entry before its agents, as the
// outcomes do. A second run finds nothing to change.
func (d *Dispatcher) recoverQueue(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession) error {
	var open []ports.QueueEntry
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		open, err = d.d.Entries.OpenEntries(ctx, tx, q.TenantID, q.QueueID)
		return err
	})
	if err != nil {
		return fmt.Errorf("recover queue: %w", err)
	}
	calls, err := d.d.LiveCalls.List(ctx, q.TenantID)
	if err != nil {
		return fmt.Errorf("recover queue: list live calls: %w", err)
	}
	liveCall := map[uuid.UUID]bool{}
	liveEntry := map[uuid.UUID]bool{}
	for _, c := range calls {
		liveCall[uuid.UUID(c.CallID)] = true
		if c.QueueEntry != nil {
			liveEntry[uuid.UUID(*c.QueueEntry)] = true
		}
	}
	var cancels []offerCancel
	lost := 0
	for _, e := range open {
		if liveCall[e.CallID] || liveEntry[e.ID] {
			continue
		}
		lost++
		c, err := d.closeLost(ctx, q, session, e.ID)
		if err != nil {
			return fmt.Errorf("recover queue: close entry %s: %w", e.ID, err)
		}
		cancels = append(cancels, c...)
	}
	strays, err := d.strayOffers(ctx, q, session, calls)
	if err != nil {
		return fmt.Errorf("recover queue: stray offer legs: %w", err)
	}
	d.cancelOffers(ctx, q, append(cancels, strays...))
	if lost > 0 || len(strays) > 0 {
		d.d.Logger.Info("pbx: queue recovered", "tenant_id", q.TenantID, "queue_id", q.QueueID,
			"entries_lost", lost, "stray_offers", len(strays))
	}
	return nil
}

// closeLost closes one entry whose call is gone with end_reason lost and
// returns the offers to cancel. An entry that has ended meanwhile is left.
func (d *Dispatcher) closeLost(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, entryID uuid.UUID) ([]offerCancel, error) {
	var cancels []offerCancel
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		cancels = nil
		e, err := d.d.Entries.LockEntry(ctx, tx, q.TenantID, entryID)
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		switch e.Status {
		case domain.EntryWaiting, domain.EntryOffered:
			effects, err := d.d.Outcomes.abandonAs(ctx, tx, q.TenantID, e, domain.EndReasonLost)
			for _, eff := range effects {
				cancels = append(cancels, offerCancel{offer: eff.CancelOffer, reason: eff.CancelReason})
			}
			return err
		case domain.EntryConnected:
			return d.d.Outcomes.ended(ctx, tx, q.TenantID, e, domain.EndReasonLost)
		}
		return nil
	})
	return cancels, err
}

// strayOffers returns the offers of live offer legs on q's calls that no
// ringing or connected entry owns: the call's entry is not offered or
// connected, or under another offer. A call whose entry is another
// queue's is that queue's dispatcher's to recover; a leg on a call with no
// entry cannot be placed in a queue and is left.
func (d *Dispatcher) strayOffers(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, calls []telephonyports.LiveCall) ([]offerCancel, error) {
	var out []offerCancel
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		out = nil
		seen := map[uuid.UUID]bool{}
		for _, c := range calls {
			if c.QueueEntry == nil || !hasOfferLeg(c) {
				continue
			}
			e, err := d.d.Entries.GetEntry(ctx, tx, q.TenantID, uuid.UUID(*c.QueueEntry))
			if errors.Is(err, ports.ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			if e.QueueID != q.QueueID {
				continue
			}
			owned := e.Status == domain.EntryOffered || e.Status == domain.EntryConnected
			for _, p := range c.Participants {
				if p.QueueOffer == nil {
					continue
				}
				offer := uuid.UUID(*p.QueueOffer)
				if (owned && offer == e.OfferID) || seen[offer] {
					continue
				}
				seen[offer] = true
				out = append(out, offerCancel{offer: offer, reason: CancelStrayLeg})
			}
		}
		return nil
	})
	return out, err
}

func hasOfferLeg(c telephonyports.LiveCall) bool {
	for _, p := range c.Participants {
		if p.QueueOffer != nil {
			return true
		}
	}
	return false
}

// cancelOffers hangs up the offers' legs through QueueMedia. Cancel is
// idempotent; a failure is logged, since the entries are already settled.
func (d *Dispatcher) cancelOffers(ctx context.Context, q ports.DispatchQueue, cancels []offerCancel) {
	for _, c := range cancels {
		if c.offer == uuid.Nil {
			continue
		}
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), offerTimeout)
		err := d.d.Media.Cancel(cctx, telephonyports.OfferID(c.offer), c.reason)
		cancel()
		if err != nil {
			d.d.Logger.Warn("pbx: recovery could not cancel an offer", "tenant_id", q.TenantID, "queue_id", q.QueueID, "offer_id", c.offer, "error", err)
		}
	}
}
