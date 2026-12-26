package application

import "time"

// SetIVRPromptBound shortens the bound on a prompt that never reports
// finished (maxIVRPromptDuration), so a test need not wait two minutes.
func (s *Service) SetIVRPromptBound(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ivrPromptBound = d
}
