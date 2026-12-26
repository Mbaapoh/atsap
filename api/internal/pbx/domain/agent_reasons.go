package domain

// SystemReason is a fixed reason the platform sets itself; a person never
// selects one (LLD-03 §3.1.1 reason-code catalogue).
type SystemReason struct {
	Code  string
	Label string
}

// SystemReasons are the system reasons this release sets: dnd, supervisor
// and the dialler's come with the changes that set them.
var SystemReasons = []SystemReason{
	{Code: ReasonLogin, Label: "Logged in, not ready"},
	{Code: ReasonMissed, Label: "Missed calls"},
	{Code: ReasonOffline, Label: "Phone offline"},
}

// SystemReasonLabel returns the label of a system reason.
func SystemReasonLabel(code string) (string, bool) {
	for _, r := range SystemReasons {
		if r.Code == code {
			return r.Label, true
		}
	}
	return "", false
}

// IsSystemReason reports whether code is one of SystemReasons.
func IsSystemReason(code string) bool {
	_, ok := SystemReasonLabel(code)
	return ok
}

// PolicyReasons is the reason list NextAgentState sees: the tenant's codes
// followed by the system reasons, marked system so none is selectable.
func PolicyReasons(tenant []AgentReason) []AgentReason {
	out := make([]AgentReason, 0, len(tenant)+len(SystemReasons))
	out = append(out, tenant...)
	for _, r := range SystemReasons {
		out = append(out, AgentReason{Code: r.Code, Enabled: true, System: true})
	}
	return out
}
