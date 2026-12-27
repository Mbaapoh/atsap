package application

import (
	"context"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
	"atsap-api/internal/telephony/ports"
)

// SetIVRPromptBound shortens the bound on a prompt that never reports
// finished (maxIVRPromptDuration), so a test need not wait two minutes.
func (s *Service) SetIVRPromptBound(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ivrPromptBound = d
}

// SetQueueAnsweredDeadline shortens the deadline on QueueOutcome.Answered
// (ports.QueueAnsweredDeadline), so a test need not wait two seconds.
func (s *Service) SetQueueAnsweredDeadline(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueAnsweredDeadline = d
}

// SetQueueOutcomeRetry shortens the retry of a failed outcome delivery:
// the first wait and the whole budget (outcomeRetryFirst, outcomeRetryBudget).
func (s *Service) SetQueueOutcomeRetry(first, budget time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.outcomeRetryFirst, s.outcomeRetryBudget = first, budget
}

// SetQueueBusyTone shortens the busy tone of a busy refusal
// (queueBusyToneDuration), so a test need not wait three seconds.
func (s *Service) SetQueueBusyTone(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueBusyTone = d
}

// LockCallForTest takes a call's lock (lockCall), so a test can stand in
// for a holder that keeps it across a slow engine step.
func (s *Service) LockCallForTest(id shareddomain.CallID) func() {
	return s.lockCall(id)
}

// EnsureBridgeForTest is ensureBridge, for the bridge-creation tests.
func (s *Service) EnsureBridgeForTest(ctx context.Context, id shareddomain.CallID) (ports.BridgeID, error) {
	return s.ensureBridge(ctx, id)
}
