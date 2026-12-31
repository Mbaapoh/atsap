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
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"atsap-api/internal/pbx/domain"
	"atsap-api/internal/pbx/ports"
	corepostgres "atsap-api/internal/postgres"
	"atsap-api/internal/recordingstore"
	rspg "atsap-api/internal/recordingstore/postgres"
	shareddomain "atsap-api/internal/shared/domain"
	telephonyports "atsap-api/internal/telephony/ports"
)

// Voicemail deposit session (pbx-voicemail task 3.4, design D3, D4, D6, D12).
// Implements telephony-core's narrow VoicemailSession port over the pure
// domain.BuildDeposit plan and recording_handoffs journal.

const (
	handoffPurposeVoicemailDeposit = "voicemail"
	vmSpoolPrefix                  = "vm-"
	soundBeep                      = "sound:beep"
	reasonVoicemailDeposited       = "voicemail_deposited"
	reasonVoicemailShort           = "voicemail_short"
	reasonVoicemailError           = "voicemail_error"
)

// errStoredGreetingKeyInvalid is returned when a stored greeting row holds a
// malformed storage key, without echoing the key string into caller or
// telephony Warn logs (design D11, PRD principle 4).
var errStoredGreetingKeyInvalid = errors.New("stored greeting key invalid")

// VoicemailCountReader reads current mailbox message counts inside tx.
type VoicemailCountReader interface {
	CountByMailbox(ctx context.Context, tx pgx.Tx, tenantID shareddomain.TenantID, mailboxID uuid.UUID) (newCount, savedCount int, err error)
}

// VoicemailHandoffStore persists recording_handoffs rows for voicemail
// deposits inside the caller's tenant transaction.
type VoicemailHandoffStore interface {
	Create(ctx context.Context, tx pgx.Tx, h rspg.Handoff) error
	MarkFinished(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID, durationMS int, at time.Time) error
	Delete(ctx context.Context, tx pgx.Tx, tenant shareddomain.TenantID, id uuid.UUID) error
}

// VoicemailSpoolDeleter removes discarded recordings from the engine spool
// (for example messages shorter than 2 s).
type VoicemailSpoolDeleter interface {
	Delete(ctx context.Context, name string) error
}

// VoicemailDepositDeps configures voicemail deposit sessions on Service.
type VoicemailDepositDeps struct {
	Counts      VoicemailCountReader
	Handoffs    VoicemailHandoffStore
	Spool       VoicemailSpoolDeleter
	DefaultRef  recordingstore.StoreRef
	WakeHandoff func()
	Logger      *slog.Logger
}

// depositHandoffMeta matches the JSON payload consumed by the voicemail
// deposit completer (mailbox_id, message_id, caller identity, received_at;
// never storage keys or engine paths, design D11).
type depositHandoffMeta struct {
	MailboxID    uuid.UUID `json:"mailbox_id"`
	MessageID    uuid.UUID `json:"message_id"`
	CallerNumber string    `json:"caller_number,omitempty"`
	CallerName   string    `json:"caller_name,omitempty"`
	ReceivedAt   time.Time `json:"received_at,omitempty"`
}

type depositPhase int

const (
	phaseInit depositPhase = iota
	phaseFullPrompt
	phaseGreetingPrimary
	phaseGreetingTrailing
	phaseBeep
	phaseRecording
	phaseDone
)

// VoicemailDepositSession drives one caller leaving a voicemail message in
// mailboxID (design D6). Safe for sequential invocation from telephony's
// per-call lock.
type VoicemailDepositSession struct {
	pool       *corepostgres.Pool
	mailboxes  ports.MailboxStore
	deps       VoicemailDepositDeps
	tenantID   shareddomain.TenantID
	mailboxID  uuid.UUID
	reason     domain.DepositReason
	callerNum  string
	callerName string
	now        func() time.Time
	logger     *slog.Logger

	mu         sync.Mutex
	state      domain.DepositState
	phase      depositPhase
	plan       domain.DepositPlan
	storeRefs  map[string]string
	handoffID  uuid.UUID
	spoolName  string
	callerLeft bool
}

var _ telephonyports.VoicemailSession = (*VoicemailDepositSession)(nil)

// NewVoicemailDepositSession builds a deposit session for mailboxID.
func NewVoicemailDepositSession(
	pool *corepostgres.Pool,
	mailboxes ports.MailboxStore,
	deps VoicemailDepositDeps,
	tenantID shareddomain.TenantID,
	mailboxID uuid.UUID,
	reason domain.DepositReason,
	callerNum, callerName string,
	now func() time.Time,
) *VoicemailDepositSession {
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	if deps.DefaultRef == "" {
		deps.DefaultRef = recordingstore.PlatformLocal
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &VoicemailDepositSession{
		pool:       pool,
		mailboxes:  mailboxes,
		deps:       deps,
		tenantID:   tenantID,
		mailboxID:  mailboxID,
		reason:     reason,
		callerNum:  callerNum,
		callerName: callerName,
		now:        now,
		logger:     logger,
		state:      domain.DepositGreeting,
		phase:      phaseInit,
	}
}

// State returns the current pure domain deposit state (for inspection in tests).
func (d *VoicemailDepositSession) State() domain.DepositState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.state
}

// Start loads the mailbox, greetings, and message count, computes
// domain.BuildDeposit, and returns the initial Answer + Play/PlayStored commands.
func (d *VoicemailDepositSession) Start(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	var (
		mb        ports.MailboxRecord
		greetings domain.MailboxGreetingRefs
		storeRefs map[string]string
		msgCount  int
	)
	err := d.pool.WithTenant(ctx, d.tenantID, func(ctx context.Context, tx pgx.Tx) error {
		var rerr error
		mb, rerr = d.mailboxes.GetMailbox(ctx, tx, d.tenantID, d.mailboxID)
		if rerr != nil {
			return rerr
		}
		if !mb.Mailbox.Config.Enabled {
			return ports.ErrMailboxNotFound
		}
		greetings, storeRefs, rerr = d.mailboxes.GetMailboxGreetings(ctx, tx, d.tenantID, d.mailboxID)
		if rerr != nil {
			return rerr
		}
		if d.deps.Counts != nil {
			newCnt, savedCnt, cerr := d.deps.Counts.CountByMailbox(ctx, tx, d.tenantID, d.mailboxID)
			if cerr != nil {
				return cerr
			}
			msgCount = newCnt + savedCnt
		}
		return nil
	})
	if err != nil {
		d.state = domain.DepositFailed
		d.phase = phaseDone
		return nil, err
	}

	d.plan = domain.BuildDeposit(mb.Mailbox, greetings, d.reason, msgCount)
	d.storeRefs = storeRefs

	if d.plan.Full {
		d.phase = phaseFullPrompt
		return []telephonyports.MediaCommand{
			{Kind: telephonyports.MediaCommandAnswer},
			{Kind: telephonyports.MediaCommandPlay, Media: toSoundURIs(d.plan.Greeting.Prompts)},
		}, nil
	}

	d.state = domain.DepositGreeting
	d.phase = phaseGreetingPrimary
	cmds := []telephonyports.MediaCommand{{Kind: telephonyports.MediaCommandAnswer}}
	if d.plan.Greeting.StoredKey != "" {
		cmd, kerr := d.storedGreetingCommand(d.plan.Greeting.StoredKey)
		if kerr != nil {
			d.state = domain.DepositFailed
			d.phase = phaseDone
			return nil, kerr
		}
		cmds = append(cmds, cmd)
	} else {
		cmds = append(cmds, telephonyports.MediaCommand{
			Kind:  telephonyports.MediaCommandPlay,
			Media: toSoundURIs(d.plan.Greeting.Prompts),
		})
	}
	return cmds, nil
}

func (d *VoicemailDepositSession) storedGreetingCommand(rawKey string) (telephonyports.MediaCommand, error) {
	key, kerr := recordingstore.ParseKey(d.tenantID, rawKey)
	if kerr != nil {
		// Never return or Warn-log the raw storage key (design D11).
		d.logger.Debug("pbx: invalid stored greeting key",
			"tenant_id", d.tenantID.String(), "mailbox_id", d.mailboxID.String(), "error", kerr)
		return telephonyports.MediaCommand{}, errStoredGreetingKeyInvalid
	}
	ref := recordingstore.StoreRef(d.storeRefs[rawKey])
	if ref == "" {
		ref = d.deps.DefaultRef
	}
	return telephonyports.MediaCommand{
		Kind:     telephonyports.MediaCommandPlayStored,
		StoreRef: ref,
		Key:      key,
	}, nil
}

// On handles one MediaEvent from the telephony session runner.
func (d *VoicemailDepositSession) On(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if d.phase == phaseDone {
		return nil, nil
	}

	switch ev.Kind {
	case telephonyports.MediaEventDigit:
		return d.onDigit(ev.Digit)
	case telephonyports.MediaEventPlaybackFinished, telephonyports.MediaEventPlaybackFailed:
		return d.onPlaybackDone(ctx)
	case telephonyports.MediaEventRecordingFinished:
		return d.onRecordingFinished(ctx, ev)
	case telephonyports.MediaEventRecordingFailed:
		return d.onRecordingFailed(ctx)
	case telephonyports.MediaEventCallerLeft:
		return d.onCallerLeft(ctx)
	default:
		return nil, nil
	}
}

func (d *VoicemailDepositSession) onDigit(digit string) ([]telephonyports.MediaCommand, error) {
	if digit != domain.DepositTerminateKey {
		return nil, nil
	}
	if d.phase != phaseGreetingPrimary && d.phase != phaseGreetingTrailing {
		return nil, nil
	}
	// '#' skips the remainder of the greeting straight to the beep (design D6).
	if next, err := domain.DepositTransition(d.state, domain.DepositEventSkipToBeep); err == nil {
		d.state = next
	}
	d.phase = phaseBeep
	return []telephonyports.MediaCommand{
		{Kind: telephonyports.MediaCommandStopPlayback},
		{Kind: telephonyports.MediaCommandPlay, Media: []string{soundBeep}},
	}, nil
}

func (d *VoicemailDepositSession) onPlaybackDone(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	switch d.phase {
	case phaseFullPrompt:
		d.phase = phaseDone
		d.state = domain.DepositDiscarded
		return []telephonyports.MediaCommand{
			{Kind: telephonyports.MediaCommandHangup, Reason: d.plan.HangupReason},
		}, nil

	case phaseGreetingPrimary:
		if len(d.plan.Greeting.TrailingPrompts) > 0 {
			d.phase = phaseGreetingTrailing
			return []telephonyports.MediaCommand{
				{Kind: telephonyports.MediaCommandPlay, Media: toSoundURIs(d.plan.Greeting.TrailingPrompts)},
			}, nil
		}
		if next, err := domain.DepositTransition(d.state, domain.DepositEventGreetingDone); err == nil {
			d.state = next
		}
		d.phase = phaseBeep
		return []telephonyports.MediaCommand{
			{Kind: telephonyports.MediaCommandPlay, Media: []string{soundBeep}},
		}, nil

	case phaseGreetingTrailing:
		if next, err := domain.DepositTransition(d.state, domain.DepositEventGreetingDone); err == nil {
			d.state = next
		}
		d.phase = phaseBeep
		return []telephonyports.MediaCommand{
			{Kind: telephonyports.MediaCommandPlay, Media: []string{soundBeep}},
		}, nil

	case phaseBeep:
		return d.beginRecording(ctx)
	default:
		return nil, nil
	}
}

func (d *VoicemailDepositSession) beginRecording(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	msgID := uuid.New()
	key := recordingstore.VoicemailMessageKey(d.tenantID, d.mailboxID, msgID)
	spoolName, err := randomVMSpoolName()
	if err != nil {
		d.state = domain.DepositFailed
		d.phase = phaseDone
		return nil, fmt.Errorf("generate voicemail spool name: %w", err)
	}
	handoffID := uuid.New()
	now := d.now()
	metaBytes, err := json.Marshal(depositHandoffMeta{
		MailboxID:    d.mailboxID,
		MessageID:    msgID,
		CallerNumber: d.callerNum,
		CallerName:   d.callerName,
		ReceivedAt:   now,
	})
	if err != nil {
		d.state = domain.DepositFailed
		d.phase = phaseDone
		return nil, fmt.Errorf("marshal voicemail handoff meta: %w", err)
	}

	// Open the recording_handoffs row BEFORE issuing Record so an API
	// restart mid-message can recover the spool file (design D4, D12).
	if d.deps.Handoffs != nil {
		err = d.pool.WithTenant(ctx, d.tenantID, func(ctx context.Context, tx pgx.Tx) error {
			return d.deps.Handoffs.Create(ctx, tx, rspg.Handoff{
				TenantID:      d.tenantID,
				ID:            handoffID,
				Purpose:       handoffPurposeVoicemailDeposit,
				SpoolName:     spoolName,
				StorageKey:    key.String(),
				StoreRef:      d.deps.DefaultRef,
				Meta:          metaBytes,
				State:         rspg.HandoffRecording,
				NextAttemptAt: now,
			})
		})
		if err != nil {
			d.state = domain.DepositFailed
			d.phase = phaseDone
			return nil, fmt.Errorf("open voicemail handoff row: %w", err)
		}
	}

	d.handoffID = handoffID
	d.spoolName = spoolName
	d.phase = phaseRecording
	return []telephonyports.MediaCommand{{
		Kind:        telephonyports.MediaCommandRecord,
		Name:        spoolName,
		MaxSeconds:  d.plan.MaxSeconds,
		MaxSilence:  d.plan.MaxSilenceSeconds,
		TerminateOn: d.plan.TerminateOn,
		Beep:        false,
	}}, nil
}

func (d *VoicemailDepositSession) onRecordingFinished(ctx context.Context, ev telephonyports.MediaEvent) ([]telephonyports.MediaCommand, error) {
	if d.phase != phaseRecording {
		return nil, nil
	}
	d.phase = phaseDone
	durationMS := int(ev.Duration.Milliseconds())

	if !domain.IsDepositLongEnough(durationMS) {
		if next, err := domain.DepositTransition(d.state, domain.DepositEventRecordShort); err == nil {
			d.state = next
		}
		d.discardHandoffAndSpool(ctx)
		if d.callerLeft {
			return nil, nil
		}
		return []telephonyports.MediaCommand{
			{Kind: telephonyports.MediaCommandHangup, Reason: reasonVoicemailShort},
		}, nil
	}

	if d.deps.Handoffs != nil && d.handoffID != uuid.Nil {
		now := d.now()
		err := d.pool.WithTenant(ctx, d.tenantID, func(ctx context.Context, tx pgx.Tx) error {
			return d.deps.Handoffs.MarkFinished(ctx, tx, d.tenantID, d.handoffID, durationMS, now)
		})
		if err != nil {
			if next, terr := domain.DepositTransition(d.state, domain.DepositEventRecordFailed); terr == nil {
				d.state = next
			}
			// Leave the hand-off row (still in state "recording") and spool
			// file intact so restart recovery (task 3.6) can still deposit it.
			d.logger.Warn("pbx: mark voicemail handoff finished failed",
				"tenant_id", d.tenantID.String(), "mailbox_id", d.mailboxID.String(), "error", err)
			if d.callerLeft {
				return nil, nil
			}
			return []telephonyports.MediaCommand{
				{Kind: telephonyports.MediaCommandHangup, Reason: reasonVoicemailError},
			}, nil
		}
		if d.deps.WakeHandoff != nil {
			d.deps.WakeHandoff()
		}
	}

	if next, err := domain.DepositTransition(d.state, domain.DepositEventRecordFinished); err == nil {
		d.state = next
	}
	if d.callerLeft {
		return nil, nil
	}
	return []telephonyports.MediaCommand{
		{Kind: telephonyports.MediaCommandHangup, Reason: reasonVoicemailDeposited},
	}, nil
}

func (d *VoicemailDepositSession) onRecordingFailed(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	if d.phase != phaseRecording {
		return nil, nil
	}
	d.phase = phaseDone
	if next, err := domain.DepositTransition(d.state, domain.DepositEventRecordFailed); err == nil {
		d.state = next
	}
	d.discardHandoffAndSpool(ctx)
	if d.callerLeft {
		return nil, nil
	}
	return []telephonyports.MediaCommand{
		{Kind: telephonyports.MediaCommandHangup, Reason: reasonVoicemailError},
	}, nil
}

func (d *VoicemailDepositSession) onCallerLeft(ctx context.Context) ([]telephonyports.MediaCommand, error) {
	d.callerLeft = true
	if d.phase == phaseRecording {
		// Asterisk delivers ChannelRecordingFinished after hangup (design D4);
		// keep the session alive until that event completes the hand-off.
		return nil, nil
	}
	// Caller hung up before the beep / recording started: leave nothing.
	d.phase = phaseDone
	if next, err := domain.DepositTransition(d.state, domain.DepositEventCallerLeftEarly); err == nil {
		d.state = next
	} else if d.state == domain.DepositGreeting || d.state == domain.DepositRecording {
		d.state = domain.DepositDiscarded
	}
	d.discardHandoffAndSpool(ctx)
	return nil, nil
}

func (d *VoicemailDepositSession) discardHandoffAndSpool(ctx context.Context) {
	if d.deps.Handoffs != nil && d.handoffID != uuid.Nil {
		id := d.handoffID
		d.handoffID = uuid.Nil
		if err := d.pool.WithTenant(ctx, d.tenantID, func(ctx context.Context, tx pgx.Tx) error {
			return d.deps.Handoffs.Delete(ctx, tx, d.tenantID, id)
		}); err != nil && !errors.Is(err, recordingstore.ErrNotFound) {
			d.logger.Warn("pbx: delete discarded voicemail handoff failed",
				"tenant_id", d.tenantID.String(), "mailbox_id", d.mailboxID.String(), "error", err)
		}
	}
	if d.deps.Spool != nil && d.spoolName != "" {
		name := d.spoolName
		d.spoolName = ""
		if err := d.deps.Spool.Delete(ctx, name); err != nil {
			// ARI status errors include /recordings/stored/<spool-name>;
			// log only fixed text and IDs at Warn and keep the raw error at Debug (design D4/D11).
			d.logger.Warn("pbx: delete discarded voicemail spool failed",
				"tenant_id", d.tenantID.String(), "mailbox_id", d.mailboxID.String())
			d.logger.Debug("pbx: delete discarded voicemail spool error detail",
				"tenant_id", d.tenantID.String(), "mailbox_id", d.mailboxID.String(), "error", err)
		}
	}
}

func toSoundURIs(prompts []string) []string {
	out := make([]string, len(prompts))
	for i, p := range prompts {
		if len(p) >= 6 && p[:6] == "sound:" {
			out[i] = p
		} else {
			out[i] = "sound:" + p
		}
	}
	return out
}

func randomVMSpoolName() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return vmSpoolPrefix + hex.EncodeToString(raw[:]), nil
}
