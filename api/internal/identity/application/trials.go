package application

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"atsap-api/internal/identity/domain"
	"atsap-api/internal/identity/ports"
	shareddomain "atsap-api/internal/shared/domain"
)

// Trial lifecycle (self-signup-google design D4, D8). The domain decides
// each transition (domain.NextTrialState); this file applies it under the
// trial row's lock with its side effects: the tenant's status, the audit
// entry and the administrators' mail. Authorization is the caller's: the
// RPCs (task 3.4) require AuthorizeSystem. Domain refusals
// (domain.ErrTrial*, ports.ErrStale, ports.ErrNotFound) are returned as
// they are; the API maps them to the contract's texts.

// Trial audit actions (design D8).
const (
	ActionTrialRemind          = "tenant.trial.remind"
	ActionTrialExpire          = "tenant.trial.expire"
	ActionTrialPurgeDue        = "tenant.trial.purge_due"
	ActionTrialApproveOutbound = "tenant.trial.approve_outbound"
	ActionTrialExtend          = "tenant.trial.extend"
	ActionTrialEnd             = "tenant.trial.end"
	ActionTrialConvert         = "tenant.trial.convert"
)

// Sweeper timing (design D4).
const (
	// TrialSweepInterval is how often every instance sweeps; "within 15
	// minutes" in the spec leaves room for a missed tick.
	TrialSweepInterval = 5 * time.Minute
	// SignUpThrottleRetention is how long a throttle window is kept.
	SignUpThrottleRetention = 48 * time.Hour
)

// trialAdminPage bounds the administrators read for a trial's mail.
const trialAdminPage = 200

// WithTrials enables the trial lifecycle behind its store.
func (s *Service) WithTrials(store ports.TrialStore) *Service {
	clone := *s
	clone.trials = store
	return &clone
}

// WithTenantStatusObserver sets who is told after a tenant's status
// changes (pbx, design D7).
func (s *Service) WithTenantStatusObserver(o ports.TenantStatusObserver) *Service {
	clone := *s
	clone.statusObserver = o
	return &clone
}

// DefaultObserverBackoff is the wait before each retry of a failed
// tenant-status observer call: three attempts within about 1.2 s, so a
// transient engine-database blip does not leave a suspended tenant's
// phones registered.
var DefaultObserverBackoff = []time.Duration{200 * time.Millisecond, time.Second}

// DefaultObserverAttemptTimeout bounds one tenant-status observer call.
const DefaultObserverAttemptTimeout = 5 * time.Second

// notifyTenantStatus tells the observer, after the commit, retrying a
// failure with a bounded backoff. The status is already the truth, so a
// final failure is logged as an error naming the repair (`atsap-api pbx
// reconcile --fix`), never returned. The calls are not cancelled with the
// request: a caller that hangs up must not leave the projection stale;
// each attempt has its own deadline (DefaultObserverAttemptTimeout) instead.
func (s *Service) notifyTenantStatus(ctx context.Context, tenant shareddomain.TenantID, status domain.TenantStatus) {
	if s.statusObserver == nil {
		return
	}
	ctx = context.WithoutCancel(ctx)
	attempts := len(s.observerBackoff) + 1
	for attempt := 1; ; attempt++ {
		actx, cancel := context.WithTimeout(ctx, s.observerAttemptTimeout)
		err := s.statusObserver.TenantStatusChanged(actx, tenant, status)
		cancel()
		if err == nil {
			if attempt > 1 {
				s.logger.InfoContext(ctx, "identity: tenant status observer succeeded after a retry",
					"event", "tenant_status_observer_recovered", "tenant_id", tenant.String(),
					"status", string(status), "attempt", attempt)
			}
			return
		}
		if attempt == attempts {
			s.logger.ErrorContext(ctx, "identity: tenant status observer failed; run `atsap-api pbx reconcile --fix` to repair the engine projection",
				"event", "tenant_status_observer_failed", "tenant_id", tenant.String(),
				"status", string(status), "attempts", attempts, "error", err)
			return
		}
		wait := s.observerBackoff[attempt-1]
		s.logger.WarnContext(ctx, "identity: tenant status observer failed; retrying",
			"event", "tenant_status_observer_retry", "tenant_id", tenant.String(),
			"status", string(status), "attempt", attempt, "retry_in", wait.String(), "error", err)
		s.sleep(wait)
	}
}

// WithExtensionCounter sets who counts a tenant's extensions for the
// Trials view (pbx, wired at the composition root). Unset, the count
// reads 0.
func (s *Service) WithExtensionCounter(c ports.ExtensionCounter) *Service {
	clone := *s
	clone.extensionCounter = c
	return &clone
}

var errTrialsUnavailable = errors.New("trial lifecycle is not configured")

// Trial list bounds (identity.proto ListTrials).
const (
	DefaultTrialPage = 50
	MaxTrialPage     = 200
)

// TrialView is one trial with its tenant's name, administrator's email
// and extension count, as the platform administrator sees it.
type TrialView struct {
	ports.TrialListing
	ExtensionsUsed int
}

// TrialPage is one page of trials and the installation's purge-due count,
// whatever the filter.
type TrialPage struct {
	Trials        []TrialView
	PurgeDueCount int
}

// TrialFilter selects a page of trials: State "" is every state; Limit 0
// is DefaultTrialPage.
type TrialFilter struct {
	State         domain.TrialState
	Limit, Offset int
}

// ListTrials lists trials across tenants, the soonest to end first (a
// converted trial, which has no end, last), filtered by state. The caller
// authorizes (AuthorizeSystem, task 3.4). ports.ErrInvalidInput for a
// limit or offset out of range.
func (s *Service) ListTrials(ctx context.Context, f TrialFilter) (TrialPage, error) {
	if s.trials == nil {
		return TrialPage{}, errTrialsUnavailable
	}
	if f.Limit == 0 {
		f.Limit = DefaultTrialPage
	}
	if f.Limit < 1 || f.Limit > MaxTrialPage {
		return TrialPage{}, fmt.Errorf("%w: limit must be 1-%d", ports.ErrInvalidInput, MaxTrialPage)
	}
	if f.Offset < 0 {
		return TrialPage{}, fmt.Errorf("%w: offset must not be negative", ports.ErrInvalidInput)
	}
	all, err := s.trials.TrialListings(ctx)
	if err != nil {
		return TrialPage{}, err
	}
	var page TrialPage
	matching := make([]ports.TrialListing, 0, len(all))
	for _, l := range all {
		if l.State == domain.TrialPurgeDue {
			page.PurgeDueCount++
		}
		if f.State == "" || l.State == f.State {
			matching = append(matching, l)
		}
	}
	sort.SliceStable(matching, func(i, j int) bool {
		a, b := matching[i], matching[j]
		ac, bc := a.State == domain.TrialConverted, b.State == domain.TrialConverted
		if ac != bc {
			return bc
		}
		if !a.EndsAt.Equal(b.EndsAt) {
			return a.EndsAt.Before(b.EndsAt)
		}
		return a.Tenant.String() < b.Tenant.String()
	})
	if f.Offset >= len(matching) {
		return page, nil
	}
	matching = matching[f.Offset:min(len(matching), f.Offset+f.Limit)]
	page.Trials = make([]TrialView, 0, len(matching))
	for _, l := range matching {
		v, err := s.trialView(ctx, l)
		if err != nil {
			return TrialPage{}, err
		}
		page.Trials = append(page.Trials, v)
	}
	return page, nil
}

// TrialViewOf reads one tenant's trial as the Trials view shows it, for
// a mutation's answer. ports.ErrNotFound when the tenant has no trial.
func (s *Service) TrialViewOf(ctx context.Context, tenant shareddomain.TenantID) (TrialView, error) {
	if s.trials == nil {
		return TrialView{}, errTrialsUnavailable
	}
	ls, err := s.trials.TrialListings(ctx, tenant)
	if err != nil {
		return TrialView{}, err
	}
	if len(ls) == 0 {
		return TrialView{}, ports.ErrNotFound
	}
	return s.trialView(ctx, ls[0])
}

func (s *Service) trialView(ctx context.Context, l ports.TrialListing) (TrialView, error) {
	v := TrialView{TrialListing: l}
	if s.extensionCounter == nil {
		return v, nil
	}
	n, err := s.extensionCounter.CountExtensions(ctx, l.Tenant)
	if err != nil {
		return TrialView{}, fmt.Errorf("count extensions: %w", err)
	}
	v.ExtensionsUsed = n
	return v, nil
}

// TrialRequest is one platform administrator's trial operation. By is
// the administrator's person, recorded as the outbound approver;
// IfVersion is the etag the caller read; Days is for Extend only.
type TrialRequest struct {
	Actor     Actor
	By        domain.UserID
	Tenant    shareddomain.TenantID
	IfVersion int64
	Days      int
}

// GetTrial reads a tenant's trial.
func (s *Service) GetTrial(ctx context.Context, tenant shareddomain.TenantID) (ports.TrialRecord, error) {
	if s.trials == nil {
		return ports.TrialRecord{}, errTrialsUnavailable
	}
	return s.trials.GetTrial(ctx, tenant)
}

// ApproveTrialOutbound approves outbound calling. Approving an approved
// trial changes nothing and is not audited again.
func (s *Service) ApproveTrialOutbound(ctx context.Context, req TrialRequest) (ports.TrialRecord, error) {
	by := req.By
	return s.trialOperation(ctx, req, domain.TrialEvent{Kind: domain.TrialApproveOutbound, By: &by}, ActionTrialApproveOutbound)
}

// ExtendTrial extends by 1 to 30 days and reactivates an ended trial.
func (s *Service) ExtendTrial(ctx context.Context, req TrialRequest) (ports.TrialRecord, error) {
	return s.trialOperation(ctx, req, domain.TrialEvent{Kind: domain.TrialExtend, Days: req.Days}, ActionTrialExtend)
}

// EndTrial ends a trial now, which suspends the tenant.
func (s *Service) EndTrial(ctx context.Context, req TrialRequest) (ports.TrialRecord, error) {
	return s.trialOperation(ctx, req, domain.TrialEvent{Kind: domain.TrialEndNow}, ActionTrialEnd)
}

// ConvertTrial makes the trial a normal tenant: no end, no limits,
// outbound approved, the tenant active.
func (s *Service) ConvertTrial(ctx context.Context, req TrialRequest) (ports.TrialRecord, error) {
	by := req.By
	return s.trialOperation(ctx, req, domain.TrialEvent{Kind: domain.TrialConvert, By: &by}, ActionTrialConvert)
}

func (s *Service) trialOperation(ctx context.Context, req TrialRequest, ev domain.TrialEvent, action string) (ports.TrialRecord, error) {
	if s.trials == nil {
		return ports.TrialRecord{}, errTrialsUnavailable
	}
	now := s.now().UTC()
	var status domain.TenantStatus
	rec, err := s.trials.UpdateTrial(ctx, req.Tenant, func(cur ports.TrialRecord) (*ports.TrialChange, error) {
		if cur.Version != req.IfVersion {
			return nil, ports.ErrStale
		}
		next, changed, err := domain.NextTrialState(cur.TrialLifecycle, ev, now)
		if err != nil || !changed {
			return nil, err
		}
		status = tenantStatusChange(cur.TrialLifecycle, next)
		return &ports.TrialChange{Next: next, TenantStatus: status,
			Audit: trialAudit(req.Tenant, req.Actor, action, cur.TrialLifecycle, next, now)}, nil
	})
	if err != nil {
		return ports.TrialRecord{}, err
	}
	if status != "" {
		s.notifyTenantStatus(ctx, req.Tenant, status)
	}
	return rec, nil
}

// tenantStatusChange is the tenant status a transition sets: SUSPENDED
// when the trial ends, ACTIVE when an ended trial is extended or
// converted, and "" otherwise (a tenant suspended for another reason is
// left as it is).
func tenantStatusChange(cur, next domain.TrialLifecycle) domain.TenantStatus {
	switch {
	case cur.TenantActive() && !next.TenantActive():
		return domain.TenantSuspended
	case !cur.TenantActive() && next.TenantActive():
		return domain.TenantActive
	}
	return ""
}

func trialAudit(tenant shareddomain.TenantID, actor Actor, action string, before, after domain.TrialLifecycle, now time.Time) *domain.AuditEntry {
	e := domain.NewAuditEntry(tenant, actor.ID, actor.Type, action, "tenant_trial", tenant.String(),
		trialAuditState(before), trialAuditState(after), actor.IPAddress, now)
	return &e
}

func trialAuditState(t domain.TrialLifecycle) map[string]any {
	m := map[string]any{
		"state":             string(t.State),
		"ends_at":           t.EndsAt.UTC().Format(time.RFC3339),
		"outbound_approved": t.OutboundApproved,
		"tenant_status":     string(domain.TenantSuspended),
	}
	if t.TenantActive() {
		m["tenant_status"] = string(domain.TenantActive)
	}
	if t.MaxExtensions != nil {
		m["max_extensions"] = *t.MaxExtensions
	}
	if t.MaxConcurrentCalls != nil {
		m["max_concurrent_calls"] = *t.MaxConcurrentCalls
	}
	return m
}

// --- the sweeper ---------------------------------------------------------

// TrialSweepResult counts what one sweep did.
type TrialSweepResult struct {
	Reminded, Expired, PurgeDue int
	ThrottleDeleted             int64
}

// RunTrialSweeper sweeps every interval until ctx ends. Every instance
// runs it: the row lock makes a second sweeper a no-op (design D4).
func (s *Service) RunTrialSweeper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = TrialSweepInterval
	}
	for {
		if _, err := s.SweepTrials(ctx); err != nil && ctx.Err() == nil {
			s.logger.ErrorContext(ctx, "identity: trial sweep failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(interval):
		}
	}
}

// SweepTrials runs one pass: each candidate trial's due events under its
// lock, then the old throttle windows. One trial's failure does not stop
// the others; the errors are joined.
func (s *Service) SweepTrials(ctx context.Context) (TrialSweepResult, error) {
	if s.trials == nil {
		return TrialSweepResult{}, errTrialsUnavailable
	}
	now := s.now().UTC()
	var res TrialSweepResult
	var errs []error
	candidates, err := s.trials.TrialCandidates(ctx, now.Add(domain.TrialReminderLead))
	if err != nil {
		errs = append(errs, err)
	}
	for _, c := range candidates {
		kind, err := s.sweepTrial(ctx, c.Tenant, now)
		if err != nil {
			errs = append(errs, fmt.Errorf("trial %s: %w", c.Tenant, err))
			continue
		}
		switch kind {
		case domain.TrialRemind:
			res.Reminded++
		case domain.TrialExpire:
			res.Expired++
		case domain.TrialMarkPurgeDue:
			res.PurgeDue++
		}
	}
	if res.ThrottleDeleted, err = s.trials.DeleteSignUpThrottleBefore(ctx, now.Add(-SignUpThrottleRetention)); err != nil {
		errs = append(errs, err)
	}
	return res, errors.Join(errs...)
}

// sweepTrial applies the event due for one trial, re-checked under the
// row lock, and returns it (0 when none was due).
func (s *Service) sweepTrial(ctx context.Context, tenant shareddomain.TenantID, now time.Time) (domain.TrialEventKind, error) {
	// The recipients are read before the lock, so the locked section does
	// not wait on a second connection.
	recipients, err := s.trialAdminEmails(ctx, tenant)
	if err != nil {
		return 0, err
	}
	var applied domain.TrialEventKind
	var status domain.TenantStatus
	_, err = s.trials.UpdateTrial(ctx, tenant, func(cur ports.TrialRecord) (*ports.TrialChange, error) {
		applied, status = 0, ""
		due := domain.DueEvents(cur.TrialLifecycle, now)
		if len(due) == 0 {
			return nil, nil // another instance got here first
		}
		change, err := s.applyDue(ctx, tenant, cur.TrialLifecycle, due[0], now, recipients)
		if err != nil {
			return nil, err
		}
		applied, status = due[0], change.TenantStatus
		return change, nil
	})
	if err != nil {
		return 0, err
	}
	if status != "" {
		s.notifyTenantStatus(ctx, tenant, status)
	}
	return applied, nil
}

// applyDue is one sweeper event and its side effects, run under the lock.
// A reminder that reached no administrator rolls back and is retried next
// sweep (one that reached any is committed);
// an expiry is committed even when its mail fails (the tenant must be
// suspended on time), leaving expiry_notified_at empty as the record.
func (s *Service) applyDue(ctx context.Context, tenant shareddomain.TenantID, cur domain.TrialLifecycle,
	kind domain.TrialEventKind, now time.Time, recipients []string) (*ports.TrialChange, error) {
	next, _, err := domain.NextTrialState(cur, domain.TrialEvent{Kind: kind}, now)
	if err != nil {
		return nil, err
	}
	change := &ports.TrialChange{Next: next, TenantStatus: tenantStatusChange(cur, next)}
	switch kind {
	case domain.TrialRemind:
		// Committed once any administrator got it: a permanently bouncing
		// address must not make the others receive it every sweep.
		if err := s.mailTrialAny(ctx, tenant, recipients, trialReminderMail(next.EndsAt, s.consoleURL)); err != nil {
			return nil, err
		}
		change.Audit = trialAudit(tenant, SystemActor(), ActionTrialRemind, cur, next, now)
	case domain.TrialExpire:
		if err := s.mailTrial(ctx, recipients, trialExpiryMail(s.operatorContact(ctx))); err != nil {
			s.logger.ErrorContext(ctx, "identity: trial expiry mail not sent; the tenant is suspended anyway",
				"tenant_id", tenant.String(), "error", err)
		} else {
			change.Next.ExpiryNotifiedAt = &now
		}
		change.Audit = trialAudit(tenant, SystemActor(), ActionTrialExpire, cur, next, now)
	case domain.TrialMarkPurgeDue:
		change.Audit = trialAudit(tenant, SystemActor(), ActionTrialPurgeDue, cur, next, now)
	}
	return change, nil
}

type trialMail struct{ subject, body string }

func (s *Service) mailTrial(ctx context.Context, to []string, m trialMail) error {
	var errs []error
	for _, addr := range to {
		if err := s.mailer.Send(ctx, addr, m.subject, m.body); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// mailTrialAny sends m to every recipient and fails only when every send
// failed; the failed recipients are logged.
func (s *Service) mailTrialAny(ctx context.Context, tenant shareddomain.TenantID, to []string, m trialMail) error {
	var failed []string
	var errs []error
	for _, addr := range to {
		if err := s.mailer.Send(ctx, addr, m.subject, m.body); err != nil {
			failed, errs = append(failed, addr), append(errs, err)
		}
	}
	if len(failed) > 0 && len(failed) == len(to) {
		return errors.Join(errs...)
	}
	if len(failed) > 0 {
		s.logger.ErrorContext(ctx, "identity: trial mail not delivered to some administrators",
			"tenant_id", tenant.String(), "subject", m.subject, "failed", failed, "error", errors.Join(errs...))
	}
	return nil
}

// trialAdminEmails lists the tenant's active administrators' emails.
func (s *Service) trialAdminEmails(ctx context.Context, tenant shareddomain.TenantID) ([]string, error) {
	members, err := s.ListPrincipals(ctx, tenant, trialAdminPage, 0)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range members {
		if m.Principal.Status != domain.PrincipalActive || m.Principal.Email == "" {
			continue
		}
		for _, b := range m.Bindings {
			if b.Role == "TENANT_ADMIN" {
				out = append(out, m.Principal.Email)
				break
			}
		}
	}
	return out, nil
}

// operatorContact is the installation's contact for ended trials, or ""
// when sign-up is not configured.
func (s *Service) operatorContact(ctx context.Context) string {
	if s.signUp == nil {
		return ""
	}
	st, err := s.signUp.settings.GetSignUpSettings(ctx)
	if err != nil {
		s.logger.WarnContext(ctx, "identity: sign-up settings unreadable; no operator contact", "error", err)
		return ""
	}
	return st.OperatorContact
}

func trialReminderMail(endsAt time.Time, consoleURL string) trialMail {
	body := "Your AtsaPBX trial ends on " + endsAt.UTC().Format("2 January 2006 at 15:04 UTC") + ".\n\n" +
		"After that your phones stop working and nobody can sign in until the trial is extended or converted. " +
		"Your calls, recordings, voicemail and settings are kept.\n"
	if consoleURL != "" {
		body += "\nSign in: " + consoleURL + "\n"
	}
	return trialMail{subject: "Your AtsaPBX trial ends in 3 days", body: body}
}

func trialExpiryMail(contact string) trialMail {
	body := "Your AtsaPBX trial has ended. Your phones no longer work and nobody can sign in.\n\n" +
		"Your calls, recordings, voicemail and settings are kept for 30 days.\n"
	if c := strings.TrimSpace(contact); c != "" {
		body += "\nTo continue, contact " + c + ".\n"
	}
	return trialMail{subject: "Your AtsaPBX trial has ended", body: body}
}

// --- sign-in to an ended trial (design D4) -------------------------------

// trialEndedRefusal is the answer to a person who authenticated but has
// no active membership: TRIAL_ENDED with the operator's contact when one
// of their tenants is an ended trial, nil otherwise. It runs only after
// authentication, so it reveals nothing to anyone else. A refusal is
// recorded in the person's authentication history.
func (s *Service) trialEndedRefusal(ctx context.Context, user domain.UserID) error {
	if s.trials == nil {
		return nil
	}
	ended, err := s.trials.EndedTrialMember(ctx, user)
	if err != nil {
		return err
	}
	if !ended {
		return nil
	}
	s.event(ctx, &user, domain.EventSignInTrialEnded)
	return &SignUpRefusedError{Reason: SignUpTrialEnded, OperatorContact: s.operatorContact(ctx)}
}
