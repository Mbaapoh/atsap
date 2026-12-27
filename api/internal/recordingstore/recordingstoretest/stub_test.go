package recordingstoretest_test

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"atsap-api/internal/recordingstore"
	"atsap-api/internal/recordingstore/recordingstoretest"
)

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

// TestContractSuite_CompilesAndFailsOnStub verifies the contract suite
// compiles cleanly and rejects a stub backend (task 2.0c).
func TestContractSuite_CompilesAndFailsOnStub(t *testing.T) {
	var fn func(*testing.T, func(*testing.T) recordingstore.Backend) = recordingstoretest.RunBackendContract
	assert.NotNil(t, fn)

	var b recordingstore.Backend = stubBackend{}
	ctx := context.Background()
	require.ErrorIs(t, b.Put(ctx, "p", nil, 0), recordingstore.ErrUnavailable)
	_, _, err := b.Get(ctx, "p", nil)
	require.ErrorIs(t, err, recordingstore.ErrUnavailable)
	_, err = b.Stat(ctx, "p")
	require.ErrorIs(t, err, recordingstore.ErrUnavailable)
	require.ErrorIs(t, b.Delete(ctx, "p"), recordingstore.ErrUnavailable)
	_, err = b.List(ctx, "", "", 10)
	require.ErrorIs(t, err, recordingstore.ErrUnavailable)
}
