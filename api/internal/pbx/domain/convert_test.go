package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
	shareddomain "atsap-api/internal/shared/domain"
)

// v1Calendar answers the synthetic schedule of a converted v1 row the way
// the inbound router does today: the tenant's holiday calendar is keyed
// on the UTC date, and a holiday is always closed.
type v1Calendar struct {
	holidays map[string]bool
}

func (c v1Calendar) Evaluate(scheduleID string, now time.Time) domain.ScheduleAnswer {
	answer, ok := domain.EvaluateV1Schedule(scheduleID, now, c.holidays[now.UTC().Format("2006-01-02")])
	if !ok {
		panic("not a v1 schedule: " + scheduleID)
	}
	return answer
}

func extID(t *testing.T, s string) shareddomain.ExtensionID {
	t.Helper()
	id, err := shareddomain.ParseExtensionID(s)
	require.NoError(t, err)
	return id
}

// v1Today is the D-90 code path for a v1 row, driven for the routing
// decision through RouteFlow and modelled, for the menu session, on
// pbx/application/inbound_router.go (resolveTrunkCall, buildIVRMenu) and
// telephony/application/ivr.go (startIVR, IVRDigit, ivrTimeout), expressed
// as the interpreter's commands. A router refusal (404) is expressed as
// Hangup(ivr_unroutable), the as-built mapping of design D3.
//
// The menu event is applied only when today's path started a menu.
func v1Today(c domain.FlowConfig, at time.Time, holiday bool, ev *domain.Event) []domain.Command {
	route, ok := domain.RouteFlow(c, at, holiday)
	if !ok || route.ExtensionID == nil {
		return []domain.Command{hangupCmd(domain.ReasonIVRUnroutable)}
	}
	if route.Closed || len(c.Menu) == 0 {
		return []domain.Command{routeExt(route.ExtensionID.String())}
	}
	if ev == nil {
		return []domain.Command{answerCmd, playCmd(c.Prompt)}
	}
	if ev.Kind == domain.EventPlaybackFinished {
		// The menu's timer starts when its prompt finishes (ivr-caller-feedback 1.5).
		timeout := c.MenuTimeoutSeconds
		if timeout <= 0 {
			timeout = 5
		}
		return []domain.Command{timerCmd(timeout)}
	}
	var dest *shareddomain.ExtensionID
	reason := ""
	switch ev.Kind {
	case domain.EventDigit:
		dest, reason = c.InvalidExtensionID, domain.ReasonIVRInvalidInput
		if to, ok := c.Menu[ev.Digit]; ok {
			dest = &to
		}
	case domain.EventTimeout:
		dest, reason = c.NoInputExtensionID, domain.ReasonIVRNoInput
	default:
		return nil
	}
	if dest == nil {
		return []domain.Command{stopCmd, hangupCmd(reason)}
	}
	return []domain.Command{stopCmd, routeExt(dest.String())}
}

// v1Shapes is every shape a stored v1 row can take (migrations 0024 and
// 0025): open and closed destinations each set or not, the window open all
// day, same-day or overnight, with or without a menu, a menu with each
// fallback set or not, its timeout default or set, and a prompt with no
// menu (time routing only).
func v1Shapes(t *testing.T) map[string]domain.FlowConfig {
	t.Helper()
	open := extID(t, "11111111-1111-4111-8111-111111111111")
	closed := extID(t, "22222222-2222-4222-8222-222222222222")
	sales := extID(t, "33333333-3333-4333-8333-333333333333")
	support := extID(t, "44444444-4444-4444-8444-444444444444")
	noInput := extID(t, "55555555-5555-4555-8555-555555555555")
	invalid := extID(t, "66666666-6666-4666-8666-666666666666")
	day := func(c domain.FlowConfig) domain.FlowConfig {
		c.BusinessStartMinute, c.BusinessEndMinute = 9*60, 17*60+30
		return c
	}
	menu := map[string]shareddomain.ExtensionID{"1": sales, "2": support}
	return map[string]domain.FlowConfig{
		"open only, all day":                {OpenExtensionID: &open},
		"open only, day window":             day(domain.FlowConfig{OpenExtensionID: &open}),
		"open and closed, all day":          {OpenExtensionID: &open, ClosedExtensionID: &closed},
		"open and closed, day window":       day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed}),
		"open and closed, overnight window": {OpenExtensionID: &open, ClosedExtensionID: &closed, BusinessStartMinute: 22 * 60, BusinessEndMinute: 6 * 60},
		"closed only, day window":           day(domain.FlowConfig{ClosedExtensionID: &closed}),
		"closed only, overnight window":     {ClosedExtensionID: &closed, BusinessStartMinute: 22 * 60, BusinessEndMinute: 6 * 60},
		"same extension open and closed":    day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &open}),
		"prompt without menu":               day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "welcome"}),
		"menu with fallbacks":               day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "press", Menu: menu, MenuTimeoutSeconds: 8, NoInputExtensionID: &noInput, InvalidExtensionID: &invalid}),
		"menu without fallbacks":            day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "press", Menu: menu}),
		"menu with no-input only":           day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "press", Menu: menu, NoInputExtensionID: &noInput}),
		"menu with invalid only":            day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "press", Menu: menu, InvalidExtensionID: &invalid}),
		"menu fallbacks reuse an option":    day(domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, Prompt: "press", Menu: menu, NoInputExtensionID: &sales, InvalidExtensionID: &sales}),
		"menu without closed":               day(domain.FlowConfig{OpenExtensionID: &open, Prompt: "press", Menu: menu, NoInputExtensionID: &noInput}),
		"menu all day":                      {OpenExtensionID: &open, Prompt: "press", Menu: menu, MenuTimeoutSeconds: 60},
		"menu without open":                 day(domain.FlowConfig{ClosedExtensionID: &closed, Prompt: "press", Menu: menu}),
	}
}

// Every v1 shape converts to a graph that passes the structural rules, the
// same way every time.
func TestConvertV1_EveryShapeIsAValidDeterministicGraph(t *testing.T) {
	for name, cfg := range v1Shapes(t) {
		t.Run(name, func(t *testing.T) {
			g, err := domain.ConvertV1(cfg)
			require.NoError(t, err)
			assert.Equal(t, 2, g.SchemaVersion)
			require.NoError(t, g.ValidateStructure())
			again, err := domain.ConvertV1(cfg)
			require.NoError(t, err)
			assert.Equal(t, g, again, "node ids and shape are deterministic")
			entry := g.Nodes[g.Entry]
			require.Equal(t, domain.NodeSchedule, entry.Kind, "the entry is the synthetic schedule (D5)")
			assert.Equal(t, domain.V1ScheduleID(cfg.BusinessStartMinute, cfg.BusinessEndMinute), entry.Schedule.ScheduleID)
		})
	}
}

// Spec scenario "Rolling back to an old revision" (design D5): every v1
// shape routes through Step over its converted graph exactly as the D-90
// path routes the row, at every minute of a week that includes a holiday,
// on entry and on every menu event.
func TestConvertV1_RoutesIdenticallyToV1(t *testing.T) {
	holiday := "2026-12-25"
	cal := v1Calendar{holidays: map[string]bool{holiday: true}}
	start := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC) // Monday
	events := []domain.Event{{Kind: domain.EventPlaybackFinished}, {Kind: domain.EventTimeout}, digit("*"), digit("#")}
	for d := range 10 {
		events = append(events, digit(string(rune('0'+d))))
	}
	for name, cfg := range v1Shapes(t) {
		t.Run(name, func(t *testing.T) {
			g, err := domain.ConvertV1(cfg)
			require.NoError(t, err)
			for m := 0; m < 7*24*60; m++ {
				at := start.Add(time.Duration(m) * time.Minute)
				isHoliday := at.Format("2006-01-02") == holiday
				node, _, got := domain.Step(g, g.Entry, 0, entered(), at, noNumbers{cal})
				want := v1Today(cfg, at, isHoliday, nil)
				require.Equal(t, want, got, "entry at %s", at)
				if g.Nodes[node].Kind != domain.NodeMenu {
					continue
				}
				for _, ev := range events {
					_, _, got := domain.Step(g, node, 0, ev, at, noNumbers{cal})
					require.Equal(t, v1Today(cfg, at, isHoliday, &ev), got, "event %+v at %s", ev, at)
				}
			}
		})
	}
}

// Spec scenario "A closed flow with no destination refuses": a stored v1
// row with no closed destination converts to a hangup closed branch, so it
// is not a dead end and still refuses the call, with a stated reason.
func TestConvertV1_ClosedWithoutDestinationHangsUpNotSilent(t *testing.T) {
	open := extID(t, "11111111-1111-4111-8111-111111111111")
	cfg := domain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 9 * 60, BusinessEndMinute: 17 * 60}
	g, err := domain.ConvertV1(cfg)
	require.NoError(t, err)
	require.NoError(t, g.ValidateStructure())

	closedNode := g.Nodes[g.Nodes[g.Entry].Schedule.Closed]
	require.Equal(t, domain.NodeHangup, closedNode.Kind)
	assert.Equal(t, domain.ReasonIVRUnroutable, closedNode.Hangup.Reason)

	night := time.Date(2026, 12, 22, 20, 0, 0, 0, time.UTC)
	_, _, cmds := domain.Step(g, g.Entry, 0, entered(), night, noNumbers{v1Calendar{}})
	assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRUnroutable)}, cmds)
}

// The synthetic schedule is the row's UTC window on all seven days; start
// equal to end is open all day, and a holiday answers holiday.
func TestConvertV1_SyntheticScheduleIsTheUTCWindowEveryDay(t *testing.T) {
	id := domain.V1ScheduleID(22*60, 6*60)
	at := func(day, h int) time.Time { return time.Date(2026, 12, day, h, 0, 0, 0, time.UTC) }
	for day := 21; day <= 27; day++ {
		a, ok := domain.EvaluateV1Schedule(id, at(day, 23), false)
		require.True(t, ok)
		assert.Equal(t, domain.ScheduleOpen, a)
		a, _ = domain.EvaluateV1Schedule(id, at(day, 12), false)
		assert.Equal(t, domain.ScheduleClosed, a)
	}
	a, _ := domain.EvaluateV1Schedule(domain.V1ScheduleID(0, 0), at(22, 3), false)
	assert.Equal(t, domain.ScheduleOpen, a)
	a, _ = domain.EvaluateV1Schedule(domain.V1ScheduleID(0, 0), at(22, 3), true)
	assert.Equal(t, domain.ScheduleHoliday, a)
	// Only the canonical spelling parses: aliases of a real window are refused.
	for _, alias := range []string{"v1-utc-+540-1020", "v1-utc-0540-1020x", "v1-utc-540-1020-1", "v1-utc- 540-1020"} {
		if alias == domain.V1ScheduleID(540, 1020) {
			continue
		}
		_, ok := domain.EvaluateV1Schedule(alias, at(22, 3), false)
		assert.False(t, ok, "alias %q must not parse", alias)
	}
	_, ok := domain.EvaluateV1Schedule("sched-real", at(22, 3), false)
	assert.False(t, ok, "a real schedule id is not a v1 window")
}

// A row today's validation would never store (a menu without a prompt) is
// refused rather than converted into a graph that cannot be published.
func TestConvertV1_MenuWithoutPromptIsRefused(t *testing.T) {
	open := extID(t, "11111111-1111-4111-8111-111111111111")
	_, err := domain.ConvertV1(domain.FlowConfig{OpenExtensionID: &open,
		Menu: map[string]shareddomain.ExtensionID{"1": open}})
	require.ErrorIs(t, err, domain.ErrGraphMenuPromptMissing)
}

// A deprecated v1 publish request (task 3.3) translates into exactly the
// graph a stored v1 row converts to; a structural refusal is the
// GraphError naming the node, and the v1 field rules still apply.
func TestTranslateV1Request(t *testing.T) {
	open, closed := shareddomain.NewExtensionID(), shareddomain.NewExtensionID()
	c := domain.FlowConfig{OpenExtensionID: &open, ClosedExtensionID: &closed, BusinessStartMinute: 480, BusinessEndMinute: 1080,
		Prompt: "sound:welcome", Menu: map[string]shareddomain.ExtensionID{"1": open}}
	want, err := domain.ConvertV1(c)
	require.NoError(t, err)
	got, err := domain.TranslateV1Request(c)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	_, err = domain.TranslateV1Request(domain.FlowConfig{OpenExtensionID: &open, Menu: map[string]shareddomain.ExtensionID{"1": open}})
	var ge *domain.GraphError
	require.ErrorAs(t, err, &ge)
	assert.Equal(t, `node "menu": menu needs a prompt`, err.Error(), "the refusal is the node's, with no conversion prefix")

	_, err = domain.TranslateV1Request(domain.FlowConfig{})
	assert.ErrorIs(t, err, domain.ErrFlowDestinationMissing)
	_, err = domain.TranslateV1Request(domain.FlowConfig{OpenExtensionID: &open, BusinessStartMinute: 1440})
	assert.Error(t, err, "v1 hours outside the day are refused")
	_, err = domain.TranslateV1Request(domain.FlowConfig{OpenExtensionID: &open, Prompt: "sound:p", Menu: map[string]shareddomain.ExtensionID{"*": open}})
	assert.Error(t, err, "a v1 menu key is a digit")
}
