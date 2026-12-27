package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// mediaTimeout bounds QueueMedia.Announce and Leave, which run after
// commit.
const mediaTimeout = 10 * time.Second

// timers applies the dispatcher tick's timer rows to the plan's waiting
// callers (LLD-03 §3.3.2 rows 4-5, then the §3.3.1 announcements; design
// D6): an exit closes the entry overflowed and sends the caller on; an
// announcement is recorded on the entry, then played. The expected-wait
// samples are read only when a position or wait announcement is due.
func (d *Dispatcher) timers(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, p plan) error {
	cfg := p.queue.Config
	now := d.d.Now()
	entries := make([]domain.TimedEntry, len(p.entries))
	for i, e := range p.entries {
		entries[i] = domain.TimedEntry{View: e.EntryView,
			History: domain.AnnouncementHistory{LastAnnouncedAt: e.LastAnnouncedAt, LastPeriodicAt: e.LastPeriodicAt}}
	}
	actions := domain.PlanWaitTimers(cfg, entries, p.members, nil, now)
	if speaksWait(cfg, actions) {
		var talk []time.Duration
		err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			talk, err = d.d.Entries.RecentTalkTimes(ctx, tx, q.TenantID, q.QueueID, now.Add(-ports.AHTSampleWindow), ports.AHTSampleLimit)
			return err
		})
		if err != nil {
			return err
		}
		actions = domain.PlanWaitTimers(cfg, entries, p.members, domain.HandlingTimes(talk, cfg.WrapUpSeconds), now)
	}
	for _, a := range actions {
		var err error
		if a.Exit != nil {
			err = d.exit(ctx, q, session, p, a.EntryID, now)
		} else {
			err = d.announce(ctx, q, session, a.EntryID, *a.Announcement, now)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// speaksWait reports whether a due announcement may speak the expected
// wait, which needs the handling samples.
func speaksWait(cfg domain.QueueConfig, actions []domain.WaitAction) bool {
	if cfg.AnnounceMode != domain.AnnounceEWT && cfg.AnnounceMode != domain.AnnounceBoth {
		return false
	}
	for _, a := range actions {
		if a.Announcement != nil && a.Announcement.Kind == domain.AnnouncementPositionWait {
			return true
		}
	}
	return false
}

// announce records the announcement's start on the waiting entry, then
// plays it. An entry that is no longer waiting hears nothing; a caller who
// is gone or with an agent is left to the outcomes.
func (d *Dispatcher) announce(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, entryID uuid.UUID, a domain.Announcement, now time.Time) error {
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return d.d.Entries.MarkAnnounced(ctx, tx, q.TenantID, entryID, a.Kind, now)
	})
	if errors.Is(err, ports.ErrQueueEntryMoved) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("announce entry %s: %w", entryID, err)
	}
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaTimeout)
	defer cancel()
	if err := d.d.Media.Announce(actx, telephonyports.QueueEntryID(entryID), a.Media); err != nil {
		level := d.d.Logger.Warn
		if errors.Is(err, telephonyports.ErrCallGone) || errors.Is(err, telephonyports.ErrNotQueued) {
			level = d.d.Logger.Debug
		}
		level("pbx: queue announcement not played", "entry_id", entryID, "kind", a.Kind, "error", err)
	}
	return nil
}

// exit closes a waiting entry whose maximum wait or leave-empty grace ran
// out (one transaction: the entry locked and re-checked, then overflowed
// with its event and outbox fact), then resolves the exit's destination
// through the flow resolver and has telephony Leave with it (design D4
// item 2). pbx-core decided the leave, so no CallerLeft follows.
func (d *Dispatcher) exit(ctx context.Context, q ports.DispatchQueue, session ports.DispatchSession, p plan, entryID uuid.UUID, now time.Time) error {
	var (
		closed ports.QueueEntry
		exit   domain.QueueExit
	)
	err := session.InTenant(ctx, func(ctx context.Context, tx pgx.Tx) error {
		e, err := d.d.Entries.LockEntry(ctx, tx, q.TenantID, entryID)
		if errors.Is(err, ports.ErrNotFound) {
			return errNoOffer
		}
		if err != nil {
			return err
		}
		due, ok := domain.DueExit(p.queue.Config, e.EntryView, p.members, now)
		if !ok {
			return errNoOffer // offered, answered or gone since the plan
		}
		exit = due
		closed, err = d.d.Outcomes.overflow(ctx, tx, q.TenantID, e, p.queue.Config, exit)
		return err
	})
	if errors.Is(err, errNoOffer) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("exit entry %s: %w", entryID, err)
	}
	lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), mediaTimeout)
	defer cancel()
	d.leave(lctx, q.TenantID, closed, exit.Destination)
	return nil
}

// leave sends the caller of the closed entry to dest. A destination that
// cannot be resolved, or a Leave the engine refuses, ends the call
// overflow_failed. A caller already gone abandons any queue entry the
// resolution made.
func (d *Dispatcher) leave(ctx context.Context, tenant shareddomain.TenantID, closed ports.QueueEntry, dest *domain.FlowDestination) {
	entry := telephonyports.QueueEntryID(closed.ID)
	res := telephonyports.IVRResolution{Refused: QueueOverflowFailed}
	if dest != nil && d.d.Overflow != nil {
		r, err := d.d.Overflow.ResolveQueueExit(ctx, tenant, closed, *dest)
		if err != nil {
			d.d.Logger.Warn("pbx: queue exit destination could not be resolved", "entry_id", closed.ID, "kind", dest.Kind, "error", err)
		} else {
			res = r
		}
	}
	err := d.d.Media.Leave(ctx, entry, res)
	switch {
	case err == nil:
		return
	case errors.Is(err, telephonyports.ErrCallGone) || errors.Is(err, telephonyports.ErrNotQueued):
		d.d.Logger.Debug("pbx: queue exit for a caller no longer waiting", "entry_id", closed.ID, "error", err)
		d.abandonNext(ctx, res)
		return
	}
	d.d.Logger.Error("pbx: queue exit failed; ending the call", "entry_id", closed.ID, "error", err)
	d.abandonNext(ctx, res)
	if res.Refused == QueueOverflowFailed {
		return
	}
	if err := d.d.Media.Leave(ctx, entry, telephonyports.IVRResolution{Refused: QueueOverflowFailed}); err != nil {
		d.d.Logger.Error("pbx: end the call of a failed queue exit", "entry_id", closed.ID, "error", err)
	}
}

// abandonNext abandons the entry a queue resolution made for a caller who
// never reached it.
func (d *Dispatcher) abandonNext(ctx context.Context, res telephonyports.IVRResolution) {
	if res.Queue == nil {
		return
	}
	if err := d.d.Outcomes.CallerLeft(ctx, res.Queue.EntryID); err != nil {
		d.d.Logger.Warn("pbx: abandon the next queue's entry of a caller who never reached it", "entry_id", res.Queue.EntryID, "error", err)
	}
}
