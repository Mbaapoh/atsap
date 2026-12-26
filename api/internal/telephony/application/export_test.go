package application

import "time"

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
