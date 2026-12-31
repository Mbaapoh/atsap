package ari

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// PutMailbox sets the message-waiting indicator counts on an external MWI
// mailbox (res_mwi_external + res_ari_mailboxes; pbx-voicemail design D8,
// SPIKE-V2). Asterisk answers 204 and pushes SIP NOTIFYs to any endpoint
// or AOR referencing name.
func (c *Client) PutMailbox(ctx context.Context, name string, oldMessages, newMessages int) error {
	if name == "" {
		return errors.New("ari: mailbox name is required")
	}
	if oldMessages < 0 || newMessages < 0 {
		return fmt.Errorf("ari: mailbox counts must be non-negative (new=%d, old=%d)", newMessages, oldMessages)
	}
	q := url.Values{}
	q.Set("oldMessages", strconv.Itoa(oldMessages))
	q.Set("newMessages", strconv.Itoa(newMessages))
	_, err := c.do(ctx, http.MethodPut, fmt.Sprintf("/mailboxes/%s?%s", url.PathEscape(name), q.Encode()), nil)
	return err
}

// DeleteMailbox removes an external MWI mailbox. A 404 from Asterisk is
// treated as success so deletion is idempotent.
func (c *Client) DeleteMailbox(ctx context.Context, name string) error {
	if name == "" {
		return errors.New("ari: mailbox name is required")
	}
	_, err := c.do(ctx, http.MethodDelete, fmt.Sprintf("/mailboxes/%s", url.PathEscape(name)), nil)
	var statusErr *StatusError
	if errors.As(err, &statusErr) && statusErr.Code == http.StatusNotFound {
		return nil
	}
	return err
}
