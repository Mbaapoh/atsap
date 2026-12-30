package ports

import (
	"context"
	"time"

	"atsap-api/internal/recordingstore"
	shareddomain "atsap-api/internal/shared/domain"
)

// VoicemailSession is telephony-core's narrow Program-runner subset for
// voicemail deposit and phone retrieval (pbx-voicemail design D6; LLD-01 §11).
// Telephony executes MediaCommands in order over MediaGateway and MediaStager
// and feeds MediaEvents back without interpreting voicemail state.
type VoicemailSession interface {
	Start(ctx context.Context) ([]MediaCommand, error)
	On(ctx context.Context, ev MediaEvent) ([]MediaCommand, error)
}

// MediaCommandKind names one engine instruction returned by VoicemailSession.
type MediaCommandKind int

// Voicemail media commands (design D6).
const (
	MediaCommandAnswer MediaCommandKind = iota
	MediaCommandPlay
	MediaCommandPlayStored
	MediaCommandStopPlayback
	MediaCommandCollect
	MediaCommandRecord
	MediaCommandHangup
)

// MediaCommand is one instruction executed by the voicemail session runner.
// Only the fields matching Kind are read.
type MediaCommand struct {
	Kind MediaCommandKind

	// MediaCommandPlay: one or more engine media URIs played in order as a
	// single ARI playback.
	Media []string

	// MediaCommandPlayStored: encrypted recording staged via MediaStager.
	// Empty StoreRef defaults to recordingstore.PlatformLocal.
	StoreRef recordingstore.StoreRef
	Key      recordingstore.Key

	// MediaCommandCollect (task 5.2): DTMF digit collection.
	MaxDigits  int
	Terminator string
	InterDigit time.Duration
	Timeout    time.Duration

	// MediaCommandRecord: engine stored recording parameters (design D4).
	Name        string
	MaxSeconds  int
	MaxSilence  int
	TerminateOn string
	Beep        bool

	// MediaCommandHangup: termination reason and optional busy tone.
	Reason   string
	BusyTone bool
}

// MediaEventKind names one event delivered back to VoicemailSession.On.
type MediaEventKind int

// Voicemail media events (design D6).
const (
	MediaEventDigit MediaEventKind = iota
	MediaEventCollected
	MediaEventPlaybackFinished
	MediaEventPlaybackFailed
	MediaEventRecordingFinished
	MediaEventRecordingFailed
	MediaEventTimeout
	MediaEventCallerLeft
)

// MediaEvent is one event fed to VoicemailSession.On.
type MediaEvent struct {
	Kind     MediaEventKind
	Digit    string
	Digits   string
	Name     string
	Duration time.Duration
	Cause    string
}

// RecordRequest configures a channel recording on the media engine
// (pbx-voicemail design D4, ARI POST /channels/{id}/record).
type RecordRequest struct {
	Name               string
	Format             string
	MaxDurationSeconds int
	MaxSilenceSeconds  int
	TerminateOn        string
	IfExists           string
	Beep               bool
}

// MediaStager decrypts a stored recording and stages it so the media
// engine can play it, returning the engine media URI and an idempotent
// release closure that removes the staged copy (design D4, D14; SPIKE-V1).
type MediaStager interface {
	Stage(ctx context.Context, tenant shareddomain.TenantID, ref recordingstore.StoreRef, key recordingstore.Key) (mediaURI string, release func(), err error)
}
