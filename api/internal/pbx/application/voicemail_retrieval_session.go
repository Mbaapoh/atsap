package application

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	identitydomain "atsap-api/internal/identity/domain"
	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonydomain "atsap-api/internal/telephony/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Phone voicemail retrieval session (*97, *98, and flow voicemail_main;
// pbx-voicemail design D1, D6, D9; task 5.3).

// VoicemailGreetingHandoffPurpose is the recording_handoffs.purpose value for
// phone-recorded voicemail greetings (design D4, D6, D12; task 5.3).
const VoicemailGreetingHandoffPurpose = "voicemail_greeting"

const (
	retrievalSpoolPrefix        = "vm-"
	retrievalMaxGreetingSeconds = 60
	retrievalMaxSilenceSeconds  = 10
	retrievalCollectInterDigit  = 3 * time.Second
	retrievalCollectTimeout     = 10 * time.Second
	retrievalMaxMailboxAttempts = 3
	retrievalMessagePageLimit   = 200
	auditVoicemailPinChanged    = "voicemail.pin_changed"
)

var (
	// errGreetingHandoffUnconfigured is returned when phone greeting recording
	// or acceptance is attempted without a recording hand-off store.
	errGreetingHandoffUnconfigured = errors.New("voicemail greeting handoff store is not configured")
	// errStoredMessageKeyInvalid is returned when a stored voicemail message
	// row holds a malformed storage key, without echoing the raw key into
	// telephony Warn logs (design D11, PRD principle 4).
	errStoredMessageKeyInvalid = errors.New("stored voicemail message key invalid")
)

// RetrievalHandoffStore persists recording_handoffs rows for accepted phone
// greetings inside the caller's tenant transaction.
type RetrievalHandoffStore interface {
	Create(ctx context.Context, tx pgx.Tx, h rspg.Handoff) error
	MarkFinished(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, durationMS int, at time.Time) error
	Delete(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID) error
}

// RetrievalSpoolDeleter removes discarded or cancelled greeting recordings
// from the engine spool.
type RetrievalSpoolDeleter interface {
	Delete(ctx context.Context, name string) error
}

// VoicemailRetrievalDeps configures phone voicemail retrieval sessions on
// Service (*97/*98 and flow voicemail_main).
type VoicemailRetrievalDeps struct {
	Messages    ports.VoicemailMessageQueryStore
	Settings    ports.VoicemailSettingsStore
	Pins        ports.PhonePinStore
	Hasher      *PinHasher
	MWI         ports.VoicemailMWISetter
	Audit       AuditAppender
	Outbox      ports.OutboxWriter
	Handoffs    RetrievalHandoffStore
	Spool       RetrievalSpoolDeleter
	DefaultRef  recordingstore.StoreRef
	WakeHandoff func()
	Logger      *slog.Logger
}

// ErrPinNotSet is returned by VerifyPhonePin when no phone PIN has been set
// for the extension.
var ErrPinNotSet = errors.New("phone PIN is not set")

// VerifyPhonePin verifies pin against extID's stored Argon2id hash inside a
// single tenant transaction holding FOR UPDATE on extension_pins, and updates
// the 15-minute lock window with one atomic conditional UPDATE ... RETURNING
// (pbx-voicemail design D9, task 5.3).
//
// Holding the row lock across the lock check, Argon2id compare, and
// clear/failure update serializes concurrent guesses on the same extension so
// parallel calls cannot exceed 5 guesses per 15 minutes.
//
// A locked PIN is indistinguishable from a wrong PIN: it leaves the lock
// window untouched and returns PinWrong (or PinWrongHangUp on the 3rd attempt
// in the call). Returns ErrPinNotSet when no PIN is configured.
func VerifyPhonePin(
	ctx context.Context,
	pool *corepostgres.Pool,
	pins ports.PhonePinStore,
	hasher *PinHasher,
	tenantID shareddomain.TenantID,
	extID shareddomain.ExtensionID,
	pin string,
	callFailures int,
	now time.Time,
) (domain.PinAttemptResult, error) {
	if hasher == nil {
		hasher = NewPinHasher()
	}

	var result domain.PinAttemptResult
	err := pool.WithTenant(ctx, tenantID, func(ctx context.Context, tx pgx.Tx) error {
		stored, rerr := pins.GetPinForUpdate(ctx, tx, tenantID, extID)
		if errors.Is(rerr, ports.ErrNotFound) {
			return ErrPinNotSet
		}
		if rerr != nil {
			return rerr
		}

		if stored.Lock.Locked(now) {
			// Already locked: do not evaluate Argon2 or extend the lock window.
			nextFailures := callFailures + 1
			outcome := domain.PinWrong
			if nextFailures >= domain.PinAttemptsPerCall {
				outcome = domain.PinWrongHangUp
			}
			result = domain.PinAttemptResult{
				Outcome:      outcome,
				Lock:         stored.Lock,
				CallFailures: nextFailures,
			}
			return nil
		}

		correct, verr := hasher.Verify(pin, stored.Hash)
		if verr == nil && correct {
			accepted, cerr := pins.ClearPinFailures(ctx, tx, tenantID, extID, now)
			if cerr != nil {
				return cerr
			}
			if accepted {
				result = domain.PinAttemptResult{
					Outcome:      domain.PinAccepted,
					CallFailures: callFailures,
				}
				return nil
			}
		}

		lock, ferr := pins.RecordPinFailure(
			ctx, tx, tenantID, extID, now,
			domain.PinFailureWindow, domain.PinLockDuration, domain.PinLockFailures,
		)
		if ferr != nil {
			return ferr
		}

		nextFailures := callFailures + 1
		outcome := domain.PinWrong
		if nextFailures >= domain.PinAttemptsPerCall {
			outcome = domain.PinWrongHangUp
		}
		result = domain.PinAttemptResult{
			Outcome:      outcome,
			Lock:         lock,
			CallFailures: nextFailures,
		}
		return nil
	})
	if err != nil {
		return domain.PinAttemptResult{}, err
	}
	return result, nil
}

// greetingHandoffMeta is the metadata stored on a voicemail_greeting hand-off
// journal row (ids and kind only; never storage keys or paths).
type greetingHandoffMeta struct {
	MailboxID  uuid.UUID `json:"mailbox_id"`
	Kind       string    `json:"kind"`
	RecordedAt time.Time `json:"recorded_at,omitempty"`
}

// VoicemailGreetingCompleter implements recordingstore.Completer for purpose
// "voicemail_greeting": replaces the mailbox's greeting row (deleting any
// previous row so migration 0045's AFTER DELETE trigger queues the old
// encrypted audio in voicemail_purge_queue).
type VoicemailGreetingCompleter struct {
	pool     *corepostgres.Pool
	messages ports.VoicemailMessageQueryStore
	now      func() time.Time
}

var _ recordingstore.Completer = (*VoicemailGreetingCompleter)(nil)

// NewVoicemailGreetingCompleter constructs a Completer for phone-recorded greetings.
func NewVoicemailGreetingCompleter(pool *corepostgres.Pool, messages ports.VoicemailMessageQueryStore, now func() time.Time) *VoicemailGreetingCompleter {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &VoicemailGreetingCompleter{pool: pool, messages: messages, now: now}
}

// Complete persists the uploaded greeting object into voicemail_greetings,
// replacing any previous greeting of the same kind (triggering audio purge).
func (c *VoicemailGreetingCompleter) Complete(ctx context.Context, req recordingstore.HandoffMeta) error {
	var meta greetingHandoffMeta
	if err := json.Unmarshal(req.Meta, &meta); err != nil {
		return fmt.Errorf("decode greeting handoff metadata: %w", err)
	}
	if meta.MailboxID == uuid.Nil || meta.Kind == "" {
		return errors.New("greeting handoff metadata missing mailbox_id or kind")
	}
	dur := req.DurationMS
	if dur <= 0 {
		dur = 1000
	}
	at := meta.RecordedAt
	if at.IsZero() {
		at = c.now()
	}
	return c.pool.WithTenant(ctx, req.TenantID, func(ctx context.Context, tx pgx.Tx) error {
		return c.messages.ReplaceGreeting(ctx, tx, req.TenantID, meta.MailboxID, meta.Kind, req.Key.String(), req.StoreRef.String(), dur, at)
	})
}

type retrievalPhase int

const (
	retPhaseInit retrievalPhase = iota
	retPhaseAskMailbox
	retPhaseAskPin
	retPhaseMenu
	retPhaseRecordGreeting
	retPhaseReviewGreeting
	retPhaseNewPinFirst
	retPhaseNewPinConfirm
	retPhaseDone
)

// VoicemailRetrievalSession drives one phone voicemail retrieval call
// (*97, *98, or flow voicemail_main; design D1, D6, D9; task 5.3).
type VoicemailRetrievalSession struct {
	pool      *corepostgres.Pool
	mailboxes ports.MailboxStore
	deps      VoicemailRetrievalDeps
	tenantID  shareddomain.TenantID
	ownDevice bool
	callerExt *shareddomain.ExtensionID
	initNum   string
	now       func() time.Time
	logger    *slog.Logger

	mu              sync.Mutex
	phase           retrievalPhase
	state           domain.RetrievalState
	mailbox         ports.MailboxRecord
	mailboxLoaded   bool
	mailboxAttempts int
	pinFailures     int

	messages []ports.VoicemailMessageRecord
	msgIndex int

	// Pending greeting recording under review (accept 1 / re-record 2 / cancel *).
	recKind       string
	recHandoffID  uuid.UUID
	recSpoolName  string
	recStorageKey recordingstore.Key
	recDurationMS int

	// Pending first entry during PIN change (0 -> 5).
	pendingNewPin string
}

var _ telephonyports.VoicemailSession = (*VoicemailRetrievalSession)(nil)

// NewVoicemailRetrievalSession builds a phone voicemail retrieval session.
func NewVoicemailRetrievalSession(
	pool *corepostgres.Pool,
	mailboxes ports.MailboxStore,
	deps VoicemailRetrievalDeps,
	tenantID shareddomain.TenantID,
	ownDevice bool,
	callerExt *shareddomain.ExtensionID,
	mailboxNumber string,
	now func() time.Time,
) *VoicemailRetrievalSession {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	if deps.Hasher == nil {
		deps.Hasher = NewPinHasher()
	}
	if deps.DefaultRef == "" {
		deps.DefaultRef = recordingstore.PlatformLocal
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VoicemailRetrievalSession{
		pool:      pool,
		mailboxes: mailboxes,
		deps:      deps,
		tenantID:  tenantID,
		ownDevice: ownDevice,
		callerExt: callerExt,
		initNum:   strings.TrimSpace(mailboxNumber),
		now:       now,
		logger:    logger,
		phase:     retPhaseInit,
	}
}

func (s *Service) newVoicemailRetrievalSession(tenantID shareddomain.TenantID, ownDevice bool, callerExt *shareddomain.ExtensionID, mailboxNumber string) *VoicemailRetrievalSession {
	var deps VoicemailRetrievalDeps
	if s.vmRetrieval != nil {
		deps = *s.vmRetrieval
	}
	return NewVoicemailRetrievalSession(s.pool, s.mailboxes, deps, tenantID, ownDevice, callerExt, mailboxNumber, s.now)
}

func matchNonEmergencyVoicemail(dialled string, emergency domain.EmergencyNumberSet) (domain.VoicemailCodeMatch, bool) {
	if domain.IsEmergency(dialled, emergency) {
		return domain.VoicemailCodeMatch{}, false
	}
	m := domain.MatchVoicemailCode(dialled)
	return m, m.Matched
}

func (s *Service) extensionNumberLookup(ctx context.Context, tx pgx.Tx, lookupErr *error) func(string) (shareddomain.ExtensionID, bool) {
	return func(number string) (shareddomain.ExtensionID, bool) {
		e, err := s.store.FindByNumber(ctx, tx, number)
		if err != nil {
			if !errors.Is(err, ports.ErrNotFound) {
				*lookupErr = err
			}
			return shareddomain.ExtensionID{}, false
		}
		return e.ID, true
	}
}

func (s *Service) deskPhoneVoicemailDecision(
	tenantID shareddomain.TenantID,
	caller domain.Extension,
	callerPrincipal *shareddomain.PrincipalID,
	vmMatch domain.VoicemailCodeMatch,
) telephonyports.InboundDecision {
	if s.mailboxes == nil || s.vmRetrieval == nil {
		return telephonyports.InboundDecision{Refuse: telephonyports.RefusalNotFound}
	}
	targetNum := vmMatch.Mailbox
	if vmMatch.Own {
		targetNum = caller.Number
	}
	return telephonyports.InboundDecision{
		Direction:         telephonydomain.Internal,
		CallerNumber:      caller.Number,
		CallerName:        caller.DisplayName,
		CallerExtensionID: &caller.ID,
		CallerPrincipalID: callerPrincipal,
		Voicemail:         s.newVoicemailRetrievalSession(tenantID, vmMatch.Own, &caller.ID, targetNum),
	}
}

// Start answers the caller and enters mailbox/PIN authentication or the main menu.
func (r *VoicemailRetrievalSession) Start(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	cmds := []telephonyports.MediaCommand{{Kind: telephonyports.MediaCommandAnswer}}
	if r.ownDevice && r.callerExt != nil {
		mb, err := r.loadMailboxByExtension(ctx, *r.callerExt)
		if err != nil {
			r.phase = retPhaseDone
			return append(cmds,
				playCmd("vm-incorrect-mailbox"),
				hangupCmd("mailbox_not_found"),
			), nil
		}
		next, err := r.afterMailboxSelected(ctx, mb)
		if err != nil {
			return nil, err
		}
		return append(cmds, next...), nil
	}
	if r.initNum != "" {
		mb, err := r.loadMailboxByNumber(ctx, r.initNum)
		if err != nil {
			return append(cmds, r.promptMailboxNumber("vm-incorrect-mailbox")...), nil
		}
		next, err := r.afterMailboxSelected(ctx, mb)
		if err != nil {
			return nil, err
		}
		return append(cmds, next...), nil
	}
	return append(cmds, r.promptMailboxNumber("")...), nil
}

// On processes one media event from telephony's voicemail session runner.
func (r *VoicemailRetrievalSession) On(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.phase == retPhaseDone {
		return nil, nil
	}
	if ev.Kind == telephonyports.MediaEventCallerLeft {
		if r.phase == retPhaseRecordGreeting || r.phase == retPhaseReviewGreeting {
			r.discardPendingGreeting(ctx)
		}
		r.phase = retPhaseDone
		return nil, nil
	}

	switch r.phase {
	case retPhaseAskMailbox:
		return r.onAskMailbox(ctx, ev)
	case retPhaseAskPin:
		return r.onAskPin(ctx, ev)
	case retPhaseMenu:
		return r.onMenu(ctx, ev)
	case retPhaseRecordGreeting:
		return r.onRecordGreeting(ctx, ev)
	case retPhaseReviewGreeting:
		return r.onReviewGreeting(ctx, ev)
	case retPhaseNewPinFirst:
		return r.onNewPinFirst(ev)
	case retPhaseNewPinConfirm:
		return r.onNewPinConfirm(ctx, ev)
	default:
		return nil, nil
	}
}

func (r *VoicemailRetrievalSession) promptMailboxNumber(prefix string) []telephonyports.MediaCommand {
	r.phase = retPhaseAskMailbox
	var prompts []string
	if prefix != "" {
		prompts = append(prompts, prefix)
	}
	prompts = append(prompts, "vm-login")
	return []telephonyports.MediaCommand{
		playCmd(prompts...),
		collectCmd(20),
	}
}

func (r *VoicemailRetrievalSession) promptPin(prefix string) []telephonyports.MediaCommand {
	r.phase = retPhaseAskPin
	var prompts []string
	if prefix != "" {
		prompts = append(prompts, prefix)
	}
	prompts = append(prompts, "vm-password")
	return []telephonyports.MediaCommand{
		playCmd(prompts...),
		collectCmd(domain.MaxPinLength),
	}
}

func (r *VoicemailRetrievalSession) afterMailboxSelected(ctx context.Context, mb ports.MailboxRecord) ([]telephonyports.MediaCommand, error) {
	r.mailbox = mb
	r.mailboxLoaded = true

	if !mb.Mailbox.Config.Enabled {
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{
			playCmd("vm-goodbye"),
			hangupCmd(domain.ReasonVoicemailUnavailable),
		}, nil
	}

	requirePin := true
	if r.ownDevice && r.deps.Settings != nil {
		var settings domain.VoicemailSettings
		err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
			var rerr error
			settings, rerr = r.deps.Settings.GetVoicemailSettings(ctx, tx, r.tenantID)
			return rerr
		})
		if err != nil {
			return nil, err
		}
		requirePin = settings.RequirePinOwnDevice
	}

	if !requirePin {
		return r.enterMainMenu(), nil
	}
	if !mb.PinSet {
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{
			playCmd("vm-nopassword"),
			hangupCmd("no_pin_set"),
		}, nil
	}
	return r.promptPin(""), nil
}

func (r *VoicemailRetrievalSession) enterMainMenu() []telephonyports.MediaCommand {
	r.phase = retPhaseMenu
	r.state = domain.RetrievalState{
		Level:        domain.RetrievalMain,
		Folder:       domain.FolderNew,
		HasTempGreet: r.mailbox.Greetings.Temporary,
	}
	return []telephonyports.MediaCommand{playCmd(domain.MainMenuPrompts(r.state.HasTempGreet)...)}
}

func (r *VoicemailRetrievalSession) onAskMailbox(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if ev.Kind != telephonyports.MediaEventCollected && ev.Kind != telephonyports.MediaEventTimeout {
		return nil, nil
	}
	digits := strings.TrimSpace(ev.Digits)
	if digits != "" {
		mb, err := r.loadMailboxByNumber(ctx, digits)
		if err == nil {
			return r.afterMailboxSelected(ctx, mb)
		}
	}
	r.mailboxAttempts++
	if r.mailboxAttempts >= retrievalMaxMailboxAttempts {
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{
			playCmd("vm-goodbye"),
			hangupCmd("mailbox_not_found"),
		}, nil
	}
	return r.promptMailboxNumber("vm-incorrect-mailbox"), nil
}

func (r *VoicemailRetrievalSession) onAskPin(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if ev.Kind != telephonyports.MediaEventCollected && ev.Kind != telephonyports.MediaEventTimeout {
		return nil, nil
	}
	if r.deps.Pins == nil {
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{hangupCmd("voicemail_error")}, nil
	}
	res, err := VerifyPhonePin(
		ctx, r.pool, r.deps.Pins, r.deps.Hasher,
		r.tenantID, r.mailbox.Mailbox.ExtensionID, ev.Digits, r.pinFailures, r.now(),
	)
	if errors.Is(err, ErrPinNotSet) {
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{
			playCmd("vm-nopassword"),
			hangupCmd("no_pin_set"),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	r.pinFailures = res.CallFailures
	switch res.Outcome {
	case domain.PinAccepted:
		return r.enterMainMenu(), nil
	case domain.PinWrongHangUp:
		r.phase = retPhaseDone
		return []telephonyports.MediaCommand{
			playCmd("vm-incorrect", "vm-goodbye"),
			hangupCmd("pin_failed"),
		}, nil
	default:
		return r.promptPin("vm-incorrect"), nil
	}
}

func (r *VoicemailRetrievalSession) onMenu(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	switch ev.Kind {
	case telephonyports.MediaEventPlaybackFinished:
		if r.state.Level == domain.RetrievalPlaying {
			// Played to its end -> move NEW -> SAVED and publish MWI (design D6).
			if err := r.markCurrentSaved(ctx); err != nil {
				return nil, err
			}
			r.state.Level = domain.RetrievalMessage
			return []telephonyports.MediaCommand{playCmd("vm-msginstruct")}, nil
		}
		return nil, nil
	case telephonyports.MediaEventPlaybackFailed:
		if r.state.Level == domain.RetrievalPlaying {
			// Failed playback must NEVER mark a new message saved (SPIKE-V1).
			r.state.Level = domain.RetrievalMessage
			return []telephonyports.MediaCommand{playCmd("vm-msginstruct")}, nil
		}
		return nil, nil
	case telephonyports.MediaEventDigit:
		wasPlaying := r.state.Level == domain.RetrievalPlaying
		nextState, actions := domain.RetrievalStep(r.state, ev.Digit)
		r.state = nextState
		var cmds []telephonyports.MediaCommand
		if wasPlaying {
			cmds = append(cmds, telephonyports.MediaCommand{Kind: telephonyports.MediaCommandStopPlayback})
		}
		execCmds, err := r.executeActions(ctx, actions)
		if err != nil {
			return nil, err
		}
		return append(cmds, execCmds...), nil
	default:
		return nil, nil
	}
}

func (r *VoicemailRetrievalSession) executeActions(ctx context.Context, actions []domain.RetrievalCommand) ([]telephonyports.MediaCommand, error) {
	var out []telephonyports.MediaCommand
	for _, a := range actions {
		switch a.Action {
		case domain.ActionPlayPrompts:
			out = append(out, playCmd(a.Prompts...))
		case domain.ActionPlayMessage:
			cmds, err := r.handlePlayMessage(ctx, a.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, cmds...)
		case domain.ActionSeekMessage:
			// Re-issue playback of the current message (seek delta recorded in state).
			if cur, ok := r.currentMessage(); ok {
				cmd, err := r.playStoredCmd(cur)
				if err != nil {
					return nil, err
				}
				out = append(out, cmd)
			}
		case domain.ActionSaveMessage:
			if err := r.markCurrentSaved(ctx); err != nil {
				return nil, err
			}
			out = append(out, playCmd("vm-msgsaved"))
		case domain.ActionDeleteMessage:
			if err := r.deleteCurrentMessage(ctx); err != nil {
				return nil, err
			}
			out = append(out, playCmd("vm-deleted"))
		case domain.ActionRecordGreeting:
			cmds, err := r.startGreetingRecord(ctx, a.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, cmds...)
		case domain.ActionRemoveTempGreet:
			if err := r.removeTemporaryGreeting(ctx); err != nil {
				return nil, err
			}
			out = append(out, playCmd("vm-deleted", "vm-options"))
		case domain.ActionChangePin:
			r.phase = retPhaseNewPinFirst
			r.pendingNewPin = ""
			out = append(out, playCmd("vm-newpassword"), collectCmd(domain.MaxPinLength))
		case domain.ActionHangup:
			r.phase = retPhaseDone
			out = append(out, playCmd("vm-goodbye"), hangupCmd(a.Value))
		}
	}
	return out, nil
}

func (r *VoicemailRetrievalSession) handlePlayMessage(ctx context.Context, nav string) ([]telephonyports.MediaCommand, error) {
	switch nav {
	case string(domain.FolderNew), string(domain.FolderSaved):
		folder := domain.MessageFolder(nav)
		msgs, err := r.listFolder(ctx, folder)
		if err != nil {
			return nil, err
		}
		r.messages = msgs
		r.msgIndex = 0
		r.state.Folder = folder
	case "next":
		switch {
		case r.msgIndex < len(r.messages)-1:
			r.msgIndex++
		case len(r.messages) > 0 && r.msgIndex >= len(r.messages):
			r.msgIndex = len(r.messages) - 1
		default:
			r.msgIndex = len(r.messages)
		}
	case "prev":
		if r.msgIndex > 0 {
			r.msgIndex--
		}
	case "repeat":
		// Keep current index.
	}

	cur, ok := r.currentMessage()
	if !ok {
		r.state.Level = domain.RetrievalMain
		return []telephonyports.MediaCommand{playCmd("vm-nomore")}, nil
	}
	r.state.Level = domain.RetrievalPlaying
	cmd, err := r.playStoredCmd(cur)
	if err != nil {
		return nil, err
	}
	return []telephonyports.MediaCommand{cmd}, nil
}

func (r *VoicemailRetrievalSession) currentMessage() (ports.VoicemailMessageRecord, bool) {
	if r.msgIndex < 0 || r.msgIndex >= len(r.messages) {
		return ports.VoicemailMessageRecord{}, false
	}
	return r.messages[r.msgIndex], true
}

func (r *VoicemailRetrievalSession) listFolder(ctx context.Context, folder domain.MessageFolder) ([]ports.VoicemailMessageRecord, error) {
	if r.deps.Messages == nil {
		return nil, nil
	}
	var out []ports.VoicemailMessageRecord
	err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		out, rerr = r.deps.Messages.ListMessages(ctx, tx, r.tenantID, r.mailbox.Mailbox.ID, folder, ports.Page{Limit: retrievalMessagePageLimit})
		return rerr
	})
	return out, err
}

func (r *VoicemailRetrievalSession) markCurrentSaved(ctx context.Context) error {
	cur, ok := r.currentMessage()
	if !ok || cur.Folder == domain.FolderSaved || r.deps.Messages == nil {
		return nil
	}
	var newCount, savedCount int
	err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := r.deps.Messages.UpdateMessageFolder(ctx, tx, r.tenantID, cur.ID, domain.FolderSaved); err != nil {
			return err
		}
		if err := appendVoicemailFolderChangedOutbox(ctx, tx, r.deps.Outbox, r.tenantID, cur.ID, cur.MailboxID, domain.FolderSaved); err != nil {
			return err
		}
		var cerr error
		newCount, savedCount, cerr = r.deps.Messages.CountByMailbox(ctx, tx, r.tenantID, r.mailbox.Mailbox.ID)
		return cerr
	})
	if err != nil {
		return err
	}
	r.messages[r.msgIndex].Folder = domain.FolderSaved
	r.publishMWI(ctx, newCount, savedCount)
	return nil
}

func (r *VoicemailRetrievalSession) deleteCurrentMessage(ctx context.Context) error {
	cur, ok := r.currentMessage()
	if !ok || r.deps.Messages == nil {
		return nil
	}
	now := r.now()
	var newCount, savedCount int
	err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		deleted, err := r.deps.Messages.DeleteMessageByID(ctx, tx, r.tenantID, cur.ID)
		if err != nil {
			return err
		}
		if deleted {
			if err := appendVoicemailDeletedEffects(
				ctx, tx, r.deps.Audit, r.deps.Outbox, r.tenantID,
				identitydomain.SystemActorID, identitydomain.ActorSystem,
				cur,
				map[string]any{
					"extension_id": r.mailbox.Mailbox.ExtensionID.String(),
					"channel":      "phone",
				},
				now,
			); err != nil {
				return err
			}
		}
		var cerr error
		newCount, savedCount, cerr = r.deps.Messages.CountByMailbox(ctx, tx, r.tenantID, r.mailbox.Mailbox.ID)
		return cerr
	})
	if err != nil {
		return err
	}
	r.messages = append(r.messages[:r.msgIndex], r.messages[r.msgIndex+1:]...)
	// Keep msgIndex pointing at the next message (so the subsequent "next"
	// action plays what shifted into msgIndex).
	r.msgIndex--
	r.publishMWI(ctx, newCount, savedCount)
	return nil
}

func (r *VoicemailRetrievalSession) startGreetingRecord(ctx context.Context, kind string) ([]telephonyports.MediaCommand, error) {
	if r.deps.Handoffs == nil {
		return nil, errGreetingHandoffUnconfigured
	}
	greetKey, err := recordingstore.VoicemailGreetingKey(r.tenantID, r.mailbox.Mailbox.ID, kind, uuid.New())
	if err != nil {
		return nil, fmt.Errorf("build greeting storage key: %w", err)
	}
	spoolName, err := newRetrievalSpoolName()
	if err != nil {
		return nil, err
	}
	handoffID := uuid.New()
	metaBytes, err := json.Marshal(greetingHandoffMeta{
		MailboxID:  r.mailbox.Mailbox.ID,
		Kind:       kind,
		RecordedAt: r.now(),
	})
	if err != nil {
		return nil, fmt.Errorf("marshal greeting handoff metadata: %w", err)
	}
	if err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return r.deps.Handoffs.Create(ctx, tx, rspg.Handoff{
			ID:         handoffID,
			TenantID:   r.tenantID,
			SpoolName:  spoolName,
			StorageKey: greetKey.String(),
			StoreRef:   r.deps.DefaultRef,
			Purpose:    VoicemailGreetingHandoffPurpose,
			Meta:       metaBytes,
		})
	}); err != nil {
		return nil, fmt.Errorf("create greeting handoff: %w", err)
	}

	r.phase = retPhaseRecordGreeting
	r.recKind = kind
	r.recHandoffID = handoffID
	r.recSpoolName = spoolName
	r.recStorageKey = greetKey
	r.recDurationMS = 0

	return []telephonyports.MediaCommand{
		playCmd(greetingRecordPrompt(kind), "beep"),
		{
			Kind:        telephonyports.MediaCommandRecord,
			Name:        spoolName,
			MaxSeconds:  retrievalMaxGreetingSeconds,
			MaxSilence:  retrievalMaxSilenceSeconds,
			TerminateOn: "#",
			Beep:        false,
		},
	}, nil
}

func (r *VoicemailRetrievalSession) onRecordGreeting(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	switch ev.Kind {
	case telephonyports.MediaEventRecordingFinished:
		durMS := int(ev.Duration / time.Millisecond)
		if durMS <= 0 {
			durMS = 1000
		}
		r.recDurationMS = durMS
		r.phase = retPhaseReviewGreeting
		return []telephonyports.MediaCommand{playCmd("vm-review")}, nil
	case telephonyports.MediaEventRecordingFailed:
		r.discardPendingGreeting(ctx)
		r.phase = retPhaseMenu
		r.state.Level = domain.RetrievalOptions
		return []telephonyports.MediaCommand{playCmd("vm-options")}, nil
	default:
		return nil, nil
	}
}

func (r *VoicemailRetrievalSession) onReviewGreeting(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if ev.Kind != telephonyports.MediaEventDigit {
		return nil, nil
	}
	switch ev.Digit {
	case "1":
		// Accept: finish hand-off (or persist directly when no async handoff
		// store is wired) so old audio is queued for purge.
		if err := r.acceptPendingGreeting(ctx); err != nil {
			return nil, err
		}
		if r.recKind == recordingstore.GreetingTemporary {
			r.state.HasTempGreet = true
			r.mailbox.Greetings.Temporary = true
		}
		r.clearPendingGreetingFields()
		r.phase = retPhaseMenu
		r.state.Level = domain.RetrievalOptions
		return []telephonyports.MediaCommand{playCmd("vm-msgsaved", "vm-options")}, nil
	case "2":
		kind := r.recKind
		r.discardPendingGreeting(ctx)
		return r.startGreetingRecord(ctx, kind)
	case "*":
		r.discardPendingGreeting(ctx)
		r.phase = retPhaseMenu
		r.state.Level = domain.RetrievalOptions
		return []telephonyports.MediaCommand{playCmd("vm-options")}, nil
	default:
		return []telephonyports.MediaCommand{playCmd("vm-invalid", "vm-review")}, nil
	}
}

func (r *VoicemailRetrievalSession) acceptPendingGreeting(ctx context.Context) error {
	if r.deps.Handoffs == nil {
		return errGreetingHandoffUnconfigured
	}
	now := r.now()
	if err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		return r.deps.Handoffs.MarkFinished(ctx, tx, r.tenantID, r.recHandoffID, r.recDurationMS, now)
	}); err != nil {
		return fmt.Errorf("mark greeting handoff finished: %w", err)
	}
	if r.deps.WakeHandoff != nil {
		r.deps.WakeHandoff()
	}
	return nil
}

func (r *VoicemailRetrievalSession) discardPendingGreeting(ctx context.Context) {
	if r.deps.Handoffs != nil && r.recHandoffID != uuid.Nil {
		id := r.recHandoffID
		if err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
			return r.deps.Handoffs.Delete(ctx, tx, r.tenantID, id)
		}); err != nil && !errors.Is(err, recordingstore.ErrNotFound) {
			r.logger.Warn("pbx: delete discarded greeting handoff failed",
				"tenant_id", r.tenantID.String(), "mailbox_id", r.mailbox.Mailbox.ID.String(), "error", err)
		}
	}
	if r.deps.Spool != nil && r.recSpoolName != "" {
		name := r.recSpoolName
		if err := r.deps.Spool.Delete(ctx, name); err != nil {
			// ARI status errors include /recordings/stored/<spool-name>;
			// log only fixed text and IDs at Warn and keep the raw error at Debug (design D11).
			r.logger.Warn("pbx: delete discarded greeting spool failed",
				"tenant_id", r.tenantID.String(), "mailbox_id", r.mailbox.Mailbox.ID.String())
			r.logger.Debug("pbx: delete discarded greeting spool error detail",
				"tenant_id", r.tenantID.String(), "mailbox_id", r.mailbox.Mailbox.ID.String(), "error", err)
		}
	}
	r.clearPendingGreetingFields()
}

func (r *VoicemailRetrievalSession) clearPendingGreetingFields() {
	r.recKind = ""
	r.recHandoffID = uuid.Nil
	r.recSpoolName = ""
	r.recStorageKey = recordingstore.Key{}
	r.recDurationMS = 0
}

func (r *VoicemailRetrievalSession) removeTemporaryGreeting(ctx context.Context) error {
	r.state.HasTempGreet = false
	r.mailbox.Greetings.Temporary = false
	if r.deps.Messages == nil {
		return nil
	}
	now := r.now()
	return r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		removed, err := r.deps.Messages.DeleteGreeting(ctx, tx, r.tenantID, r.mailbox.Mailbox.ID, recordingstore.GreetingTemporary)
		if err != nil || !removed {
			return err
		}
		return appendVoicemailGreetingDeletedAudit(
			ctx, tx, r.deps.Audit, r.tenantID,
			identitydomain.SystemActorID, identitydomain.ActorSystem,
			r.mailbox.Mailbox.ID, recordingstore.GreetingTemporary,
			map[string]any{
				"extension_id": r.mailbox.Mailbox.ExtensionID.String(),
				"channel":      "phone",
			},
			now,
		)
	})
}

func (r *VoicemailRetrievalSession) onNewPinFirst(ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if ev.Kind != telephonyports.MediaEventCollected && ev.Kind != telephonyports.MediaEventTimeout {
		return nil, nil
	}
	if err := domain.ValidatePin(ev.Digits, r.mailbox.Mailbox.Number); err != nil {
		r.phase = retPhaseMenu
		r.state.Level = domain.RetrievalOptions
		//nolint:nilerr // weak PIN is answered by voice prompt, not a session error
		return []telephonyports.MediaCommand{playCmd("vm-invalid", "vm-options")}, nil
	}
	r.pendingNewPin = ev.Digits
	r.phase = retPhaseNewPinConfirm
	return []telephonyports.MediaCommand{
		playCmd("vm-reenterpassword"),
		collectCmd(domain.MaxPinLength),
	}, nil
}

func (r *VoicemailRetrievalSession) onNewPinConfirm(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if ev.Kind != telephonyports.MediaEventCollected && ev.Kind != telephonyports.MediaEventTimeout {
		return nil, nil
	}
	first := r.pendingNewPin
	r.pendingNewPin = ""
	r.phase = retPhaseMenu
	r.state.Level = domain.RetrievalOptions

	if ev.Digits != first {
		return []telephonyports.MediaCommand{playCmd("vm-mismatch", "vm-options")}, nil
	}
	if r.deps.Pins == nil {
		return []telephonyports.MediaCommand{playCmd("vm-options")}, nil
	}
	hash, err := r.deps.Hasher.Hash(first)
	if err != nil {
		return nil, err
	}
	now := r.now()
	if err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		if err := r.deps.Pins.SetPinHash(ctx, tx, r.tenantID, r.mailbox.Mailbox.ExtensionID, hash, now); err != nil {
			return err
		}
		if r.deps.Audit != nil {
			// Design D9: no principal is involved for phone actions; record
			// ActorSystem with channel="phone" and extension_id in after_state.
			entry := identitydomain.NewAuditEntry(
				r.tenantID, identitydomain.SystemActorID, identitydomain.ActorSystem,
				auditVoicemailPinChanged, "extension_pin", r.mailbox.Mailbox.ExtensionID.String(),
				nil,
				map[string]any{
					"extension_id": r.mailbox.Mailbox.ExtensionID.String(),
					"channel":      "phone",
					"pin":          "[redacted]",
				},
				nil, now,
			)
			if err := r.deps.Audit.AppendAuditTx(ctx, tx, entry); err != nil {
				return fmt.Errorf("audit phone pin change: %w", err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return []telephonyports.MediaCommand{playCmd("vm-passchanged", "vm-options")}, nil
}

func (r *VoicemailRetrievalSession) loadMailboxByExtension(ctx context.Context, extID shareddomain.ExtensionID) (ports.MailboxRecord, error) {
	var mb ports.MailboxRecord
	err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		mb, rerr = r.mailboxes.GetMailboxByExtension(ctx, tx, r.tenantID, extID)
		return rerr
	})
	return mb, err
}

func (r *VoicemailRetrievalSession) loadMailboxByNumber(ctx context.Context, number string) (ports.MailboxRecord, error) {
	var mb ports.MailboxRecord
	err := r.pool.WithTenant(ctx, r.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		mb, rerr = r.mailboxes.GetMailboxByNumber(ctx, tx, r.tenantID, number)
		return rerr
	})
	return mb, err
}

func (r *VoicemailRetrievalSession) publishMWI(ctx context.Context, newCount, savedCount int) {
	if r.deps.MWI == nil {
		return
	}
	if err := r.deps.MWI.SetMailboxCounts(ctx, vmMWIName(r.mailbox.Mailbox.ID), newCount, savedCount); err != nil {
		r.logger.Warn("pbx: voicemail retrieval MWI publish failed",
			"tenant_id", r.tenantID.String(), "mailbox_id", r.mailbox.Mailbox.ID.String(), "error", err)
	}
}

func playCmd(prompts ...string) telephonyports.MediaCommand {
	media := make([]string, 0, len(prompts))
	for _, p := range prompts {
		if strings.HasPrefix(p, "sound:") {
			media = append(media, p)
		} else {
			media = append(media, "sound:"+p)
		}
	}
	return telephonyports.MediaCommand{Kind: telephonyports.MediaCommandPlay, Media: media}
}

func collectCmd(maxDigits int) telephonyports.MediaCommand {
	return telephonyports.MediaCommand{
		Kind:       telephonyports.MediaCommandCollect,
		MaxDigits:  maxDigits,
		Terminator: "#",
		InterDigit: retrievalCollectInterDigit,
		Timeout:    retrievalCollectTimeout,
	}
}

func hangupCmd(reason string) telephonyports.MediaCommand {
	return telephonyports.MediaCommand{Kind: telephonyports.MediaCommandHangup, Reason: reason}
}

func (r *VoicemailRetrievalSession) playStoredCmd(rec ports.VoicemailMessageRecord) (telephonyports.MediaCommand, error) {
	key, err := recordingstore.ParseKey(rec.TenantID, rec.StorageKey)
	if err != nil {
		// Never return or Warn-log the raw storage key (design D11, PRD principle 4).
		r.logger.Debug("pbx: invalid stored voicemail message key",
			"tenant_id", r.tenantID.String(), "mailbox_id", r.mailbox.Mailbox.ID.String(),
			"message_id", rec.ID.String(), "error", err)
		return telephonyports.MediaCommand{}, errStoredMessageKeyInvalid
	}
	return telephonyports.MediaCommand{
		Kind:     telephonyports.MediaCommandPlayStored,
		Key:      key,
		StoreRef: recordingstore.StoreRef(rec.StoreRef),
	}, nil
}

func greetingRecordPrompt(kind string) string {
	switch kind {
	case recordingstore.GreetingBusy:
		return "vm-rec-busy"
	case recordingstore.GreetingName:
		return "vm-rec-name"
	case recordingstore.GreetingTemporary:
		return "vm-rec-temp"
	default:
		return "vm-rec-unv"
	}
}

func newRetrievalSpoolName() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate retrieval spool name: %w", err)
	}
	return retrievalSpoolPrefix + hex.EncodeToString(b[:]), nil
}
