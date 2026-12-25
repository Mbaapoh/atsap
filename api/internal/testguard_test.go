package internal_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestNoLiveDatabaseURLInTests fails if any Go test hard-codes the rig's
// live database; integration tests migrate down and must only default to
// the scratch database atsapbx_test.
func TestNoLiveDatabaseURLInTests(t *testing.T) {
	needle := "localhost:15432/atsapbx" + "?"
	needle2 := "127.0.0.1:15432/atsapbx" + "?"
	root := ".."
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, "_test.go") {
			return err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		s := string(b)
		if strings.Contains(s, needle) || strings.Contains(s, needle2) {
			t.Errorf("%s defaults to the live rig database; use atsapbx_test", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
