package acl

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeARIMailboxClient struct {
	putName    string
	putOld     int
	putNew     int
	deleteName string
	err        error
}

func (f *fakeARIMailboxClient) PutMailbox(_ context.Context, name string, oldMessages, newMessages int) error {
	f.putName, f.putOld, f.putNew = name, oldMessages, newMessages
	return f.err
}

func (f *fakeARIMailboxClient) DeleteMailbox(_ context.Context, name string) error {
	f.deleteName = name
	return f.err
}

func TestMailboxPublisher_SetAndDelete(t *testing.T) {
	fake := &fakeARIMailboxClient{}
	pub := newMailboxPublisher(fake)

	// Port signature is Set(ctx, name, newMessages, oldMessages); ARI
	// client signature is PutMailbox(ctx, name, oldMessages, newMessages).
	require.NoError(t, pub.Set(context.Background(), "vm_deadbeef", 2, 5))
	assert.Equal(t, "vm_deadbeef", fake.putName)
	assert.Equal(t, 2, fake.putNew)
	assert.Equal(t, 5, fake.putOld)

	require.NoError(t, pub.Delete(context.Background(), "vm_deadbeef"))
	assert.Equal(t, "vm_deadbeef", fake.deleteName)
}

func TestMailboxPublisher_ValidationAndErrorPropagation(t *testing.T) {
	boom := errors.New("ari unreachable")
	fake := &fakeARIMailboxClient{err: boom}
	pub := newMailboxPublisher(fake)

	assert.Error(t, pub.Set(context.Background(), "", 1, 0))
	assert.Error(t, pub.Set(context.Background(), "vm_1", -1, 0))
	assert.Error(t, pub.Set(context.Background(), "vm_1", 0, -1))
	assert.Error(t, pub.Delete(context.Background(), ""))

	assert.ErrorIs(t, pub.Set(context.Background(), "vm_1", 1, 0), boom)
	assert.ErrorIs(t, pub.Delete(context.Background(), "vm_1"), boom)
}
