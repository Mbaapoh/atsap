package domain_test

import (
	"fmt"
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

		tooMany := append(ok, "999")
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

func TestMenuNode_AllowsDirectDialAndPrefix(t *testing.T) {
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
	assert.True(t, leadingZero.AllowsDirectDialPrefix("0"))
	assert.True(t, leadingZero.AllowsDirectDialPrefix("02"))
	assert.False(t, leadingZero.AllowsDirectDialPrefix("2"))

	assert.True(t, m.AllowsDirectDialPrefix("1"))
	assert.True(t, m.AllowsDirectDialPrefix("20"))
	assert.False(t, m.AllowsDirectDialPrefix("3"))
	assert.False(t, m.AllowsDirectDialPrefix("1000"))

	unrestricted := domain.MenuNode{}
	assert.True(t, unrestricted.AllowsDirectDial("9999"))
	assert.True(t, unrestricted.AllowsDirectDialPrefix("9"))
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

	t.Run("disallowed collected number on terminator # fails without routing", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		g.Nodes["main"].Menu.DirectDialAllow = []string{"200"}
		dir := tenantNumbers("200", "250")

		n, _, cmds := domain.Step(g, "main", 0, digitAfter("25", "#"), stepNow, dir)
		assert.Equal(t, domain.NodeID("bad"), n)
		for _, c := range cmds {
			if c.Kind == domain.CommandRoute {
				assert.NotEqual(t, "250", c.Destination.Ref)
				assert.Equal(t, "e-bad", c.Destination.Ref)
			}
		}
	})

	t.Run("empty allow list keeps all tenant extensions reachable", func(t *testing.T) {
		g := ddGraph(true, 0, "bad")
		dir := tenantNumbers("200", "400")

		_, _, cmds := domain.Step(g, "main", 0, digitAfter("", "4"), stepNow, dir)
		assert.Contains(t, cmds, collectCmd("4"))
	})
}
