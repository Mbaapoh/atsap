package domain_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/pbx/domain"
)

func TestValidateDirectDialAllow(t *testing.T) {
	t.Run("accepts empty list", func(t *testing.T) {
		require.NoError(t, domain.ValidateDirectDialAllow(nil))
		require.NoError(t, domain.ValidateDirectDialAllow([]string{}))
	})

	t.Run("accepts single extensions, leading zeros, and same-length ascending ranges", func(t *testing.T) {
		require.NoError(t, domain.ValidateDirectDialAllow([]string{
			"100", "0200", "200-299", "0200-0299", "1234567890123456", "500-500",
		}))
	})

	t.Run("accepts exactly 64 entries and refuses 65", func(t *testing.T) {
		ok := make([]string, domain.MaxDirectDialAllowEntries)
		for i := range ok {
			ok[i] = fmt.Sprintf("%03d", i)
		}
		require.NoError(t, domain.ValidateDirectDialAllow(ok))

		tooMany := append(slices.Clone(ok), "999")
		err := domain.ValidateDirectDialAllow(tooMany)
		require.ErrorIs(t, err, domain.ErrGraphDirectDialAllow)
	})

	invalidCases := []struct {
		name  string
		entry string
	}{
		{"empty entry", ""},
		{"whitespace", " 200 "},
		{"non-numeric", "abc"},
		{"descending range", "300-200"},
		{"mismatched digit length", "90-110"},
		{"leading zero mismatch", "0200-299"},
		{"trailing dash", "200-"},
		{"leading dash", "-200"},
		{"double dash", "200-250-300"},
		{"too long", "12345678901234567"},
	}
	for _, tc := range invalidCases {
		t.Run("refuses "+tc.name, func(t *testing.T) {
			err := domain.ValidateDirectDialAllow([]string{tc.entry})
			require.ErrorIs(t, err, domain.ErrGraphDirectDialAllow)
		})
	}
}

func TestValidateMenuLimits_DirectDialAllow(t *testing.T) {
	t.Run("validates allow list even when direct_dial is false", func(t *testing.T) {
		g := ddGraph(false, 1, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"bad"}
		err := g.ValidateMenuLimits()
		var ge *domain.GraphError
		require.ErrorAs(t, err, &ge)
		assert.Equal(t, domain.NodeID("main"), ge.Node)
		assert.ErrorIs(t, err, domain.ErrGraphDirectDialAllow)

		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}
		require.NoError(t, g.ValidateMenuLimits())
	})
}

func TestMenuNode_AllowsDirectDial(t *testing.T) {
	m := domain.MenuNode{DirectDialAllow: []string{"100", "200-299", "0200-0299"}}

	assert.True(t, m.AllowsDirectDial("100"))
	assert.True(t, m.AllowsDirectDial("200"))
	assert.True(t, m.AllowsDirectDial("250"))
	assert.True(t, m.AllowsDirectDial("299"))
	assert.True(t, m.AllowsDirectDial("0250"))
	assert.False(t, m.AllowsDirectDial("199"))
	assert.False(t, m.AllowsDirectDial("300"))
	assert.False(t, m.AllowsDirectDial("2510"))

	leadingZero := domain.MenuNode{DirectDialAllow: []string{"0200-0299"}}
	assert.True(t, leadingZero.AllowsDirectDial("0250"))
	assert.False(t, leadingZero.AllowsDirectDial("250"))

	unrestricted := domain.MenuNode{}
	assert.True(t, unrestricted.AllowsDirectDial("9999"))
}

func TestExtensionNumbers_Filter(t *testing.T) {
	m := domain.MenuNode{DirectDialAllow: []string{"200"}}
	filtered := domain.ExtensionNumbers{"100", "200", "2001", "4000"}.Filter(m.AllowsDirectDial)

	assert.Equal(t, 3, filtered.MaxExtensionLength())
	assert.True(t, filtered.HasExtensionPrefix("2"))
	assert.True(t, filtered.HasExtensionPrefix("200"))
	assert.False(t, filtered.HasExtensionPrefix("2001"))
	assert.False(t, filtered.HasExtensionPrefix("1"))
	assert.False(t, filtered.HasExtensionPrefix("4"))
}

func TestStep_DirectDialAllowList(t *testing.T) {
	t.Run("disallowed existing extension fails at prefix identically to unknown extension", func(t *testing.T) {
		// Tenant has 200, 250, and 400 (no option on 4 or 9).
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}
		dir := tenantNumbers("200", "250", "400")

		// Dial 4 (exists in tenant, disallowed by allow list) vs 9 (does not exist).
		n1, a1, c1 := domain.Step(g, "main", 0, digitAfter("", "4"), stepNow, dir)
		n2, a2, c2 := domain.Step(g, "main", 0, digitAfter("", "9"), stepNow, dir)
		assert.Equal(t, n2, n1)
		assert.Equal(t, a2, a1)
		assert.Equal(t, c2, c1)
		assert.Equal(t, domain.NodeID("bad"), n1)
	})

	t.Run("disallowed extension sharing prefix with allowed entry does not collect", func(t *testing.T) {
		// Repro: allow ["200"], press "2". With disallowed "2001" in tenant vs
		// empty tenant directory, both must fail identically without collecting.
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200"}

		n1, a1, c1 := domain.Step(g, "main", 0, digit("2"), stepNow, tenantNumbers("2001"))
		n2, a2, c2 := domain.Step(g, "main", 0, digit("2"), stepNow, tenantNumbers())
		assert.Equal(t, n2, n1)
		assert.Equal(t, a2, a1)
		assert.Equal(t, c2, c1)
		assert.Equal(t, domain.NodeID("bad"), n1)
		for _, c := range c1 {
			assert.NotEqual(t, domain.CommandCollect, c.Kind)
		}
	})

	t.Run("max extension length ignores disallowed longer extensions", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}

		n1, a1, c1 := domain.Step(g, "main", 0, digitAfter("20", "0"), stepNow, tenantNumbers("200", "4000"))
		n2, a2, c2 := domain.Step(g, "main", 0, digitAfter("20", "0"), stepNow, tenantNumbers("200"))
		assert.Equal(t, n2, n1)
		assert.Equal(t, a2, a1)
		assert.Equal(t, c2, c1)
		assert.Contains(t, c1, routeNumber("200"))
		for _, c := range c1 {
			assert.NotEqual(t, domain.CommandCollect, c.Kind)
		}
	})

	t.Run("single-key option with only disallowed prefix routes immediately", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}

		n1, a1, c1 := domain.Step(g, "main", 0, digit("1"), stepNow, tenantNumbers("150", "200"))
		n2, a2, c2 := domain.Step(g, "main", 0, digit("1"), stepNow, tenantNumbers("200"))
		assert.Equal(t, n2, n1)
		assert.Equal(t, a2, a1)
		assert.Equal(t, c2, c1)
		assert.Equal(t, domain.NodeID("sales"), n1)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, c1)
	})

	t.Run("allowed extension collects and dials normally", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}
		dir := tenantNumbers("200", "250", "400")

		_, _, c1 := domain.Step(g, "main", 0, digitAfter("", "2"), stepNow, dir)
		assert.Contains(t, c1, collectCmd("2"))
		_, _, c2 := domain.Step(g, "main", 0, digitAfter("2", "5"), stepNow, dir)
		assert.Contains(t, c2, collectCmd("25"))
		_, _, c3 := domain.Step(g, "main", 0, digitAfter("25", "0"), stepNow, dir)
		assert.Contains(t, c3, routeNumber("250"))
	})

	t.Run("disallowed shorter extension fails on # and inter-digit timeout", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"2000-2099"}
		dir := tenantNumbers("20", "2001")

		nHash, _, cHash := domain.Step(g, "main", 0, digitAfter("20", "#"), stepNow, dir)
		assert.Equal(t, domain.NodeID("bad"), nHash)
		for _, c := range cHash {
			if c.Kind == domain.CommandRoute {
				assert.NotEqual(t, "20", c.Destination.Ref)
				assert.Equal(t, "e-bad", c.Destination.Ref)
			}
		}

		nTimeout, _, cTimeout := domain.Step(g, "main", 0, interDigit("20"), stepNow, dir)
		assert.Equal(t, domain.NodeID("bad"), nTimeout)
		for _, c := range cTimeout {
			if c.Kind == domain.CommandRoute {
				assert.NotEqual(t, "20", c.Destination.Ref)
				assert.Equal(t, "e-bad", c.Destination.Ref)
			}
		}
	})

	t.Run("direct_dial false ignores the allow list", func(t *testing.T) {
		g := ddGraph(false, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200-299"}
		dir := tenantNumbers("150", "200")

		nOpt, _, cOpt := domain.Step(g, "main", 0, digit("1"), stepNow, dir)
		assert.Equal(t, domain.NodeID("sales"), nOpt)
		assert.Equal(t, []domain.Command{stopCmd, routeExt("e-sales")}, cOpt)

		nBad, _, cBad := domain.Step(g, "main", 0, digit("2"), stepNow, dir)
		assert.Equal(t, domain.NodeID("bad"), nBad)
		for _, c := range cBad {
			assert.NotEqual(t, domain.CommandCollect, c.Kind)
		}
		assert.Zero(t, dir.asked)
	})

	t.Run("empty allow list keeps all tenant extensions reachable", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		dir := tenantNumbers("200", "400")

		_, _, cmds := domain.Step(g, "main", 0, digitAfter("", "4"), stepNow, dir)
		assert.Contains(t, cmds, collectCmd("4"))
	})
}
