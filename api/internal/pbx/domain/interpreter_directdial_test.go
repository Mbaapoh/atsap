package domain_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

// Task 4.2, design D8: direct dial and the * and # keys.
//
// The rules these tests pin (D8, as specified here for the implementer):
//
//   - Direct dial is a menu's DirectDial flag. Off, every key is an option
//     or invalid input, exactly as before, and the tenant's extension
//     numbers are never consulted.
//   - On, a digit 0-9 starts collecting when any extension number starts
//     with it. Precedence: a single key that matches an option routes at
//     once only when no extension number starts with it; otherwise the
//     menu waits, and if the inter-digit timeout (2 s) passes with that
//     one key collected, the option is taken.
//   - Collection ends at the tenant's longest extension number (the
//     directory's MaxExtensionLength), on the terminator #, or on the
//     inter-digit timeout; the collected number is then routed as an
//     extension_number target that pbx resolves at call time under the
//     tenant's RLS scope. A number no extension starts with is invalid
//     input at once.
//   - * is never collected: it is an option or invalid input. # as the
//     first key is an option or invalid input; while collecting it ends
//     the number.
//   - The session holds the digits collected so far: CommandCollect hands
//     them out (with the inter-digit timer), and the next EventDigit or
//     EventInterDigitTimeout hands them back in Event.Collected.
//   - Routing a dialled number leaves the call at the menu with its
//     attempts unchanged, so a RouteFailed (an unknown number) is stepped
//     as invalid input there: re-prompt while attempts < retries, then
//     the invalid branch or ivr_invalid_input. Every acting menu step
//     begins with StopPlayback, as today (a no-op when nothing plays).

// fakeLookups is a calendar that also knows the tenant's extension
// numbers, and counts how often the directory was asked.
type fakeLookups struct {
	fakeCalendar
	numbers []string
	asked   int
}

func (l *fakeLookups) MaxExtensionLength() int {
	l.asked++
	longest := 0
	for _, n := range l.numbers {
		longest = max(longest, len(n))
	}
	return longest
}

func (l *fakeLookups) HasExtensionPrefix(digits string) bool {
	l.asked++
	for _, n := range l.numbers {
		if strings.HasPrefix(n, digits) {
			return true
		}
	}
	return false
}

func (l *fakeLookups) Filter(allow func(string) bool) domain.Directory {
	l.asked++
	var out domain.ExtensionNumbers
	for _, n := range l.numbers {
		if allow(n) {
			out = append(out, n)
		}
	}
	return out
}

var _ domain.Lookups = (*fakeLookups)(nil)

func tenantNumbers(n ...string) *fakeLookups { return &fakeLookups{numbers: n} }

// ddGraph is a direct-dial menu with options on 1, 3, * and #. The tenant
// numbers used with it start with 1 (150) and 2 (201, 202), never 3.
func ddGraph(directDial bool, retries int, invalid domain.NodeID) domain.FlowGraph {
	m := menu(map[string]domain.NodeID{"1": "sales", "3": "support", "*": "star", "#": "hash"})
	m.Menu.Prompt, m.Menu.TimeoutSeconds, m.Menu.Retries = "press", 4, retries
	m.Menu.DirectDial, m.Menu.Invalid = directDial, invalid
	return graph("main", nodes{
		"main": m, "sales": gotoExt("e-sales"), "support": gotoExt("e-support"),
		"star": gotoExt("e-star"), "hash": gotoExt("e-hash"), "bad": gotoExt("e-bad"),
	})
}

func routeNumber(n string) domain.Command {
	return domain.Command{Kind: domain.CommandRoute,
		Destination: domain.FlowDestination{Kind: domain.FlowDestExtensionNumber, Ref: n}}
}

func collectCmd(digits string) domain.Command {
	return domain.Command{Kind: domain.CommandCollect, Digits: digits, Seconds: domain.DirectDialInterDigitSeconds}
}

func digitAfter(collected, k string) domain.Event {
	return domain.Event{Kind: domain.EventDigit, Digit: k, Collected: collected}
}

func interDigit(collected string) domain.Event {
	return domain.Event{Kind: domain.EventInterDigitTimeout, Collected: collected}
}

var routeFailed = domain.Event{Kind: domain.EventRouteFailed}

func TestStep_DirectDialInterDigitTimeoutIsTwoSeconds(t *testing.T) {
	assert.Equal(t, 2, domain.DirectDialInterDigitSeconds)
}

// Spec scenario "Direct dial reaches an extension".
func TestStep_DirectDialCollectsExtensionNumber(t *testing.T) {
	g := ddGraph(true, 2, "bad")

	t.Run("a full number routes once the longest length is reached", func(t *testing.T) {
		dir := tenantNumbers("150", "201", "202")
		node, attempts, cmds := domain.Step(g, "main", 1, digit("2"), stepNow, dir)
		require.Equal(t, domain.NodeID("main"), node)
		require.Equal(t, 1, attempts, "collecting is not an attempt")
		require.Equal(t, []domain.Command{stopCmd, collectCmd("2")}, cmds, "the first key stops the prompt and collects")

		node, attempts, cmds = domain.Step(g, "main", attempts, digitAfter("2", "0"), stepNow, dir)
		require.Equal(t, domain.NodeID("main"), node)
		require.Equal(t, 1, attempts)
		require.Equal(t, []domain.Command{stopCmd, collectCmd("20")}, cmds)

		node, attempts, cmds = domain.Step(g, "main", attempts, digitAfter("20", "1"), stepNow, dir)
		assert.Equal(t, domain.NodeID("main"), node, "the call stays at the menu until the number resolves")
		assert.Equal(t, 1, attempts, "an unknown number must still count against the retries")
		assert.Equal(t, []domain.Command{stopCmd, routeNumber("201")}, cmds)
	})

	t.Run("collection runs to the tenant's longest number, not the first match", func(t *testing.T) {
		dir := tenantNumbers("201", "2015")
		_, _, cmds := domain.Step(g, "main", 0, digitAfter("20", "1"), stepNow, dir)
		assert.Equal(t, []domain.Command{stopCmd, collectCmd("201")}, cmds, "201 may still be the start of 2015")
		_, _, cmds = domain.Step(g, "main", 0, interDigit("201"), stepNow, dir)
		assert.Equal(t, []domain.Command{stopCmd, routeNumber("201")}, cmds, "the inter-digit timeout ends the number")
	})

	t.Run("# ends the number", func(t *testing.T) {
		node, attempts, cmds := domain.Step(g, "main", 0, digitAfter("20", "#"), stepNow, tenantNumbers("201", "202"))
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, routeNumber("20")}, cmds)
	})

	t.Run("the inter-digit timeout routes what was collected", func(t *testing.T) {
		_, _, cmds := domain.Step(g, "main", 0, interDigit("20"), stepNow, tenantNumbers("201"))
		assert.Equal(t, []domain.Command{stopCmd, routeNumber("20")}, cmds, "pbx decides at call time whether 20 exists")
	})

	t.Run("a single key that is an option and no extension prefix routes at once", func(t *testing.T) {
		node, _, cmds := domain.Step(g, "main", 0, digit("3"), stepNow, tenantNumbers("150", "201"))
		assert.Equal(t, domain.NodeID("support"), node)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-support")}, cmds)
	})

	t.Run("a single key that is an option and an extension prefix waits, then takes the option", func(t *testing.T) {
		dir := tenantNumbers("150", "201")
		node, _, cmds := domain.Step(g, "main", 0, digit("1"), stepNow, dir)
		require.Equal(t, domain.NodeID("main"), node, "150 starts with 1: wait for more digits")
		require.Equal(t, []domain.Command{stopCmd, collectCmd("1")}, cmds)

		node, attempts, cmds := domain.Step(g, "main", 0, interDigit("1"), stepNow, dir)
		assert.Equal(t, domain.NodeID("sales"), node, "no second key: the option wins")
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cmds)

		_, _, cmds = domain.Step(g, "main", 0, digitAfter("15", "0"), stepNow, dir)
		assert.Equal(t, []domain.Command{stopCmd, routeNumber("150")}, cmds, "or the caller keys the extension")
	})

	t.Run("a key no option or extension starts with is invalid input", func(t *testing.T) {
		node, attempts, cmds := domain.Step(g, "main", 0, digit("9"), stepNow, tenantNumbers("150", "201"))
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 1, attempts)
		assert.Equal(t, announced, cmds)
	})

	t.Run("a collected number no extension starts with is invalid input at once", func(t *testing.T) {
		node, attempts, cmds := domain.Step(g, "main", 0, digitAfter("2", "9"), stepNow, tenantNumbers("201"))
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 1, attempts)
		assert.Equal(t, announced, cmds)
	})
}

// D8: an unknown number takes invalid. The session resolves the dialled
// number at call time; when pbx finds no such extension (or another
// tenant's) it steps RouteFailed, which at a menu is invalid input.
func TestStep_DirectDialUnknownNumberIsInvalidInput(t *testing.T) {
	t.Run("re-prompts while attempts remain", func(t *testing.T) {
		node, attempts, cmds := domain.Step(ddGraph(true, 2, "bad"), "main", 1, routeFailed, stepNow, tenantNumbers("201"))
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 2, attempts)
		assert.Equal(t, announced, cmds)
	})
	t.Run("then takes the invalid branch", func(t *testing.T) {
		node, attempts, cmds := domain.Step(ddGraph(true, 2, "bad"), "main", 2, routeFailed, stepNow, tenantNumbers("201"))
		assert.Equal(t, domain.NodeID("bad"), node)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-bad")}, cmds)
	})
	t.Run("or ends ivr_invalid_input without one", func(t *testing.T) {
		node, attempts, cmds := domain.Step(ddGraph(true, 0, ""), "main", 0, routeFailed, stepNow, tenantNumbers("201"))
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 0, attempts)
		assert.Equal(t, []domain.Command{stopCmd, hangupCmd(domain.ReasonIVRInvalidInput)}, cmds)
	})
	t.Run("a goto that fails to route still ends ivr_unroutable", func(t *testing.T) {
		g := graph("go", nodes{"go": gotoExt("e-gone")})
		_, _, cmds := domain.Step(g, "go", 0, routeFailed, stepNow, tenantNumbers("201"))
		assert.Equal(t, []domain.Command{hangupCmd(domain.ReasonIVRUnroutable)}, cmds)
	})
}

// Scenario "A digit routes the caller" (keys * and #) with direct dial on:
// * and # are never collected as part of a number when they start one.
func TestStep_DirectDialStarAndHashAreOptions(t *testing.T) {
	dir := tenantNumbers("150", "201")
	for key, want := range map[string]domain.NodeID{"*": "star", "#": "hash"} {
		t.Run(key+" routes its option", func(t *testing.T) {
			node, _, cmds := domain.Step(ddGraph(true, 2, "bad"), "main", 0, digit(key), stepNow, dir)
			assert.Equal(t, want, node)
			assert.Equal(t, []domain.Command{stopCmd, routeExt("e-" + string(want))}, cmds)
		})
	}
	t.Run("* without an option is invalid input", func(t *testing.T) {
		g := ddGraph(true, 2, "bad")
		delete(g.Nodes["main"].Menu.Options, "*")
		node, attempts, cmds := domain.Step(g, "main", 0, digit("*"), stepNow, dir)
		assert.Equal(t, domain.NodeID("main"), node)
		assert.Equal(t, 1, attempts)
		assert.Equal(t, announced, cmds)
	})
}

// Direct dial off: digits are options or invalid, as before 4.2, and the
// tenant's numbers are not consulted.
func TestStep_DirectDialOffKeysAreOptionsOnly(t *testing.T) {
	g := ddGraph(false, 2, "bad")
	dir := tenantNumbers("150", "201")

	node, _, cmds := domain.Step(g, "main", 0, digit("1"), stepNow, dir)
	assert.Equal(t, domain.NodeID("sales"), node, "an option routes at once even though 150 starts with 1")
	assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cmds)

	node, attempts, cmds := domain.Step(g, "main", 0, digit("2"), stepNow, dir)
	assert.Equal(t, domain.NodeID("main"), node, "an extension's first digit is invalid input")
	assert.Equal(t, 1, attempts)
	assert.Equal(t, announced, cmds)

	assert.Zero(t, dir.asked, "the directory is never asked when direct dial is off")
}
