package recordingstoretest_test

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/recordingstoretest"
)

// stubBackend fails every operation, so the contract suite must reject it.
type stubBackend struct{}

func (stubBackend) Put(context.Context, string, io.Reader, int64) error {
	return recordingstore.ErrUnavailable
}
func (stubBackend) Get(context.Context, string, *recordingstore.ByteRange) (io.ReadCloser, int64, error) {
	return nil, 0, recordingstore.ErrUnavailable
}
func (stubBackend) Stat(context.Context, string) (recordingstore.BlobInfo, error) {
	return recordingstore.BlobInfo{}, recordingstore.ErrUnavailable
}
func (stubBackend) Delete(context.Context, string) error {
	return recordingstore.ErrUnavailable
}
func (stubBackend) List(context.Context, string, string, int) ([]recordingstore.BlobInfo, error) {
	return nil, recordingstore.ErrUnavailable
}

// stubChildEnv marks the re-executed test binary that runs the contract
// suite against the stub. A failing suite cannot be observed from inside
// the same *testing.T, so the parent runs it in a child process and checks
// that every contract case failed there.
const stubChildEnv = "ATSAPBX_RECORDINGSTORE_STUB_CHILD"

// TestContractSuite_FailsOnStub runs RunBackendContract against a stub
// backend and requires every contract case to fail (task 2.0c).
func TestContractSuite_FailsOnStub(t *testing.T) {
	if os.Getenv(stubChildEnv) == "1" {
		recordingstoretest.RunBackendContract(t, func(*testing.T) recordingstore.Backend { return stubBackend{} })
		return
	}

	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestContractSuite_FailsOnStub$", "-test.v", "-test.count=1")
	cmd.Env = append(os.Environ(), stubChildEnv+"=1")
	out, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError
	require.True(t, errors.As(err, &exitErr), "the contract suite must fail on a stub; output:\n%s", out)
	for _, name := range []string{
		"put_stat_get_and_ranged_get",
		"not_found_and_idempotent_delete",
		"list_by_prefix_with_pagination",
		"atomic_put_leaves_no_object_on_reader_error",
	} {
		assert.True(t, strings.Contains(string(out), "--- FAIL: TestContractSuite_FailsOnStub/"+name),
			"contract case %q must fail on the stub; output:\n%s", name, out)
	}
}
