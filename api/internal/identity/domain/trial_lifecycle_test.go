package domain_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"atsap-api/internal/identity/domain"
)

var (
	lcStart = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	lcEnd   = lcStart.Add(14 * 24 * time.Hour)
	day     = 24 * time.Hour
)

func tp(t time.Time) *time.Time { return &t }

func lcTrial(state domain.TrialState) domain.TrialLifecycle {
	ext, calls := 5, 2
	tr := domain.TrialLifecycle{Trial: domain.Trial{
		State: state, StartedAt: lcStart, EndsAt: lcEnd,
		MaxExtensions: &ext, MaxConcurrentCalls: &calls,
	}}
	switch state {
	case domain.TrialExpired:
		tr.ExpiredAt, tr.ExpiryNotifiedAt = tp(lcEnd), tp(lcEnd)
	case domain.TrialPurgeDue:
		tr.ExpiredAt, tr.ExpiryNotifiedAt, tr.PurgeDueAt = tp(lcEnd), tp(lcEnd), tp(lcEnd.Add(30*day))
	case domain.TrialConverted:
		tr.MaxExtensions, tr.MaxConcurrentCalls = nil, nil
		tr.ConvertedAt = tp(lcStart.Add(day))
	}
	return tr
}

type transitionCase struct {
	name  string
	cur   domain.TrialLifecycle
	ev    domain.TrialEvent
	now   time.Time
	check func(t *testing.T, cur, next domain.TrialLifecycle, now time.Time)
}

// transitionCases is every accepted row of design D4.
func transitionCases(admin domain.UserID) []transitionCase {
	return []transitionCase{
		{"TRIAL Remind at end-3d", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialRemind}, lcEnd.Add(-3 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialActive || n.RemindedAt == nil || !n.RemindedAt.Equal(now) {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL Expire at end", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialExpire}, lcEnd,
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialExpired || !n.ExpiredAt.Equal(now) || !n.EndsAt.Equal(lcEnd) || n.TenantActive() {
					t.Fatalf("got %+v", n)
				}
			}},
		{"EXPIRED MarkPurgeDue at expired+30d", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialMarkPurgeDue}, lcEnd.Add(30 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialPurgeDue || !n.PurgeDueAt.Equal(now) || !n.ExpiredAt.Equal(lcEnd) {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL Extend before end adds to ends_at", func() domain.TrialLifecycle {
			tr := lcTrial(domain.TrialActive)
			tr.RemindedAt = tp(lcEnd.Add(-3 * day))
			return tr
		}(), domain.TrialEvent{Kind: domain.TrialExtend, Days: 7}, lcEnd.Add(-2 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, _ time.Time) {
				if n.State != domain.TrialActive || !n.EndsAt.Equal(lcEnd.Add(7*day)) || n.RemindedAt != nil {
					t.Fatalf("got %+v", n)
				}
			}},
		{"EXPIRED Extend counts from now, keeps expired_at", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialExtend, Days: 1}, lcEnd.Add(5 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialActive || !n.EndsAt.Equal(now.Add(day)) || !n.ExpiredAt.Equal(lcEnd) ||
					n.ExpiryNotifiedAt != nil || !n.TenantActive() {
					t.Fatalf("got %+v", n)
				}
			}},
		{"PURGE_DUE Extend 30 days clears purge_due_at", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialExtend, Days: 30}, lcEnd.Add(31 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialActive || !n.EndsAt.Equal(now.Add(30*day)) || n.PurgeDueAt != nil || n.ExpiredAt == nil {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL EndNow as Expire, end moves to now", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialEndNow}, lcStart.Add(2 * day),
			func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
				if n.State != domain.TrialExpired || !n.ExpiredAt.Equal(now) || !n.EndsAt.Equal(now) {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL EndNow at started_at keeps ends_at", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialEndNow}, lcStart,
			func(t *testing.T, _, n domain.TrialLifecycle, _ time.Time) {
				if n.State != domain.TrialExpired || !n.EndsAt.Equal(lcEnd) {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL Convert", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialConvert, By: &admin}, lcStart.Add(day),
			convertCheck(admin)},
		{"EXPIRED Convert", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialConvert, By: &admin}, lcEnd.Add(day),
			convertCheck(admin)},
		{"PURGE_DUE Convert", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialConvert, By: &admin}, lcEnd.Add(40 * day),
			convertCheck(admin)},
		{"Convert keeps an earlier approval", func() domain.TrialLifecycle {
			tr := lcTrial(domain.TrialActive)
			tr.OutboundApproved, tr.OutboundApprovedAt = true, tp(lcStart)
			return tr
		}(), domain.TrialEvent{Kind: domain.TrialConvert, By: &admin}, lcStart.Add(day),
			func(t *testing.T, _, n domain.TrialLifecycle, _ time.Time) {
				if n.State != domain.TrialConverted || !n.OutboundApprovedAt.Equal(lcStart) || n.OutboundApprovedBy != nil {
					t.Fatalf("got %+v", n)
				}
			}},
		{"TRIAL ApproveOutbound", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialApproveOutbound, By: &admin}, lcStart.Add(day),
			approveCheck(domain.TrialActive, admin)},
		{"EXPIRED ApproveOutbound", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialApproveOutbound, By: &admin}, lcEnd.Add(day),
			approveCheck(domain.TrialExpired, admin)},
	}
}

func TestNextTrialState_Transitions(t *testing.T) {
	for _, tc := range transitionCases(domain.NewUserID()) {
		t.Run(tc.name, func(t *testing.T) {
			before := tc.cur
			next, changed, err := domain.NextTrialState(tc.cur, tc.ev, tc.now)
			if err != nil || !changed {
				t.Fatalf("NextTrialState = changed %v, err %v", changed, err)
			}
			if !reflect.DeepEqual(before, tc.cur) {
				t.Fatal("cur was modified")
			}
			tc.check(t, tc.cur, next, tc.now)
		})
	}
}

func convertCheck(admin domain.UserID) func(*testing.T, domain.TrialLifecycle, domain.TrialLifecycle, time.Time) {
	return func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
		if n.State != domain.TrialConverted || !n.ConvertedAt.Equal(now) || n.MaxExtensions != nil || n.MaxConcurrentCalls != nil ||
			!n.OutboundApproved || !n.OutboundApprovedAt.Equal(now) || *n.OutboundApprovedBy != admin || !n.TenantActive() {
			t.Fatalf("got %+v", n)
		}
	}
}

func approveCheck(state domain.TrialState, admin domain.UserID) func(*testing.T, domain.TrialLifecycle, domain.TrialLifecycle, time.Time) {
	return func(t *testing.T, _, n domain.TrialLifecycle, now time.Time) {
		if n.State != state || !n.OutboundApproved || !n.OutboundApprovedAt.Equal(now) || *n.OutboundApprovedBy != admin {
			t.Fatalf("got %+v", n)
		}
	}
}

func TestNextTrialState_ApproveTwiceIsNoOp(t *testing.T) {
	tr := lcTrial(domain.TrialActive)
	tr.OutboundApproved, tr.OutboundApprovedAt = true, tp(lcStart)
	next, changed, err := domain.NextTrialState(tr, domain.TrialEvent{Kind: domain.TrialApproveOutbound}, lcStart.Add(day))
	if err != nil || changed || !reflect.DeepEqual(next, tr) {
		t.Fatalf("got changed %v err %v next %+v", changed, err, next)
	}
}

func TestNextTrialState_Refusals(t *testing.T) {
	all := []domain.TrialEventKind{domain.TrialRemind, domain.TrialExpire, domain.TrialMarkPurgeDue, domain.TrialExtend,
		domain.TrialEndNow, domain.TrialConvert, domain.TrialApproveOutbound}
	type refusal struct {
		name string
		cur  domain.TrialLifecycle
		ev   domain.TrialEvent
		now  time.Time
		want error
	}
	var tests []refusal
	for _, k := range all {
		tests = append(tests, refusal{"CONVERTED refuses event", lcTrial(domain.TrialConverted), domain.TrialEvent{Kind: k, Days: 7}, lcEnd.Add(40 * day), domain.ErrTrialConverted})
	}
	reminded := lcTrial(domain.TrialActive)
	reminded.RemindedAt = tp(lcEnd.Add(-3 * day))
	tests = append(tests,
		refusal{"Remind before end-3d", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialRemind}, lcEnd.Add(-3*day - time.Second), domain.ErrTrialEventNotDue},
		refusal{"Remind twice", reminded, domain.TrialEvent{Kind: domain.TrialRemind}, lcEnd.Add(-day), domain.ErrTrialEventNotDue},
		refusal{"Remind from EXPIRED", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialRemind}, lcEnd, domain.ErrTrialTransitionRefused},
		refusal{"Remind from PURGE_DUE", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialRemind}, lcEnd, domain.ErrTrialTransitionRefused},
		refusal{"Expire before end", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialExpire}, lcEnd.Add(-time.Second), domain.ErrTrialEventNotDue},
		refusal{"Expire from EXPIRED", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialExpire}, lcEnd.Add(day), domain.ErrTrialTransitionRefused},
		refusal{"Expire from PURGE_DUE", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialExpire}, lcEnd.Add(day), domain.ErrTrialTransitionRefused},
		refusal{"MarkPurgeDue before expired+30d", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialMarkPurgeDue}, lcEnd.Add(30*day - time.Second), domain.ErrTrialEventNotDue},
		refusal{"MarkPurgeDue from TRIAL", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialMarkPurgeDue}, lcEnd.Add(40 * day), domain.ErrTrialTransitionRefused},
		refusal{"MarkPurgeDue from PURGE_DUE", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialMarkPurgeDue}, lcEnd.Add(40 * day), domain.ErrTrialTransitionRefused},
		refusal{"Extend 0 days", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: domain.TrialExtend, Days: 0}, lcStart, domain.ErrTrialExtendOutOfRange},
		refusal{"Extend 31 days", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialExtend, Days: 31}, lcEnd, domain.ErrTrialExtendOutOfRange},
		refusal{"Extend negative", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialExtend, Days: -1}, lcEnd, domain.ErrTrialExtendOutOfRange},
		refusal{"EndNow from EXPIRED", lcTrial(domain.TrialExpired), domain.TrialEvent{Kind: domain.TrialEndNow}, lcEnd.Add(day), domain.ErrTrialAlreadyEnded},
		refusal{"EndNow from PURGE_DUE", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialEndNow}, lcEnd.Add(40 * day), domain.ErrTrialAlreadyEnded},
		refusal{"ApproveOutbound from PURGE_DUE", lcTrial(domain.TrialPurgeDue), domain.TrialEvent{Kind: domain.TrialApproveOutbound}, lcEnd.Add(40 * day), domain.ErrTrialApprovePurgeDue},
		refusal{"unknown event", lcTrial(domain.TrialActive), domain.TrialEvent{Kind: 99}, lcStart, domain.ErrTrialTransitionRefused},
	)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			next, changed, err := domain.NextTrialState(tc.cur, tc.ev, tc.now)
			if !errors.Is(err, tc.want) || changed || !reflect.DeepEqual(next, tc.cur) {
				t.Fatalf("got err %v changed %v, want %v and the trial unchanged", err, changed, tc.want)
			}
		})
	}
}

func TestDueEvents(t *testing.T) {
	reminded := lcTrial(domain.TrialActive)
	reminded.RemindedAt = tp(lcEnd.Add(-3 * day))
	tests := []struct {
		name string
		tr   domain.TrialLifecycle
		now  time.Time
		want []domain.TrialEventKind
	}{
		{"TRIAL early: nothing", lcTrial(domain.TrialActive), lcEnd.Add(-3*day - time.Second), nil},
		{"TRIAL at end-3d: Remind", lcTrial(domain.TrialActive), lcEnd.Add(-3 * day), []domain.TrialEventKind{domain.TrialRemind}},
		{"TRIAL reminded: nothing", reminded, lcEnd.Add(-time.Second), nil},
		{"TRIAL at end: Expire only", lcTrial(domain.TrialActive), lcEnd, []domain.TrialEventKind{domain.TrialExpire}},
		{"TRIAL reminded at end: Expire", reminded, lcEnd.Add(day), []domain.TrialEventKind{domain.TrialExpire}},
		{"EXPIRED early: nothing", lcTrial(domain.TrialExpired), lcEnd.Add(30*day - time.Second), nil},
		{"EXPIRED at +30d: MarkPurgeDue", lcTrial(domain.TrialExpired), lcEnd.Add(30 * day), []domain.TrialEventKind{domain.TrialMarkPurgeDue}},
		{"PURGE_DUE: nothing", lcTrial(domain.TrialPurgeDue), lcEnd.Add(90 * day), nil},
		{"CONVERTED: nothing", lcTrial(domain.TrialConverted), lcEnd.Add(90 * day), nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := domain.DueEvents(tc.tr, tc.now)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DueEvents = %v, want %v", got, tc.want)
			}
			// Every due event is accepted by NextTrialState.
			for _, k := range got {
				if _, _, err := domain.NextTrialState(tc.tr, domain.TrialEvent{Kind: k}, tc.now); err != nil {
					t.Fatalf("due event %v refused: %v", k, err)
				}
			}
		})
	}
}

func TestTrialLifecycle_Ended(t *testing.T) {
	for s, want := range map[domain.TrialState]bool{domain.TrialActive: false, domain.TrialExpired: true, domain.TrialPurgeDue: true, domain.TrialConverted: false} {
		if got := lcTrial(s).Ended(); got != want {
			t.Errorf("%s Ended = %v, want %v", s, got, want)
		}
	}
}
