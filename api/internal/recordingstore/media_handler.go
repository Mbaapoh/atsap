package recordingstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	shareddomain "atsap-api/internal/shared/domain"
)

// MediaRoutePrefix is the platform-origin HTTP route serving signed,
// decrypted recordings to the browser <audio> element (design D5, D14).
const MediaRoutePrefix = "/media/rec/"

// CorruptAudioMessage is the user-facing text returned when a stored
// recording fails AES-256-GCM integrity verification (coverage.md, D5).
const CorruptAudioMessage = "This message's audio could not be read"

// SignedURLFunc constructs the StoreConfig.Signer callback backed by
// TokenSigner, minting /media/rec/<opaque-token> URLs (design D5).
func SignedURLFunc(signer *TokenSigner) func(ctx context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key, ttl time.Duration) (string, time.Time, error) {
	return func(_ context.Context, tenant shareddomain.TenantID, ref StoreRef, key Key, ttl time.Duration) (string, time.Time, error) {
		if signer == nil {
			return "", time.Time{}, ErrUnavailable
		}
		tok, exp, err := signer.Sign(tenant, ref, key, ttl)
		if err != nil {
			return "", time.Time{}, err
		}
		return MediaRoutePrefix + tok, exp, nil
	}
}

// MediaHandler serves GET/HEAD /media/rec/{token}: verifies the opaque
// signed token in constant time, checks the owning namespace authoriser
// (so deleted rows stop playing at once), and streams decrypted audio
// with HTTP Range support and Cache-Control: private, no-store (design D5).
type MediaHandler struct {
	store  RecordingStore
	signer *TokenSigner
	authz  map[string]NamespaceAuthorizer
	logger *slog.Logger
}

// NewMediaHandler returns an http.Handler for /media/rec/{token}.
func NewMediaHandler(store RecordingStore, signer *TokenSigner, authz map[string]NamespaceAuthorizer, logger *slog.Logger) *MediaHandler {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	copied := make(map[string]NamespaceAuthorizer, len(authz))
	for ns, a := range authz {
		copied[ns] = a
	}
	return &MediaHandler{
		store:  store,
		signer: signer,
		authz:  copied,
		logger: logger,
	}
}

func (h *MediaHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	tok, ok := strings.CutPrefix(r.URL.Path, MediaRoutePrefix)
	if !ok || tok == "" || strings.Contains(tok, "/") || h.signer == nil || h.store == nil {
		http.NotFound(w, r)
		return
	}
	claims, err := h.signer.Verify(tok)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	authorizer, ok := h.authz[claims.Key.Namespace()]
	if !ok || authorizer == nil {
		http.NotFound(w, r)
		return
	}
	if err := authorizer.AuthorizeRead(r.Context(), claims.TenantID, claims.Key, claims.Ref); err != nil {
		http.NotFound(w, r)
		return
	}

	info, err := h.store.Stat(r.Context(), claims.TenantID, claims.Ref, claims.Key)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}

	byteRange, start, end, isPartial, rangeOK := parseSingleRange(r.Header.Get("Range"), info.Size)
	if !rangeOK {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", info.Size))
		http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
		return
	}

	contentLen := info.Size
	if isPartial {
		contentLen = end - start + 1
	}

	if r.Method == http.MethodHead {
		writeAudioHeaders(w, info.Size, start, end, contentLen, isPartial)
		return
	}

	rc, _, err := h.store.Get(r.Context(), claims.TenantID, claims.Ref, claims.Key, byteRange)
	if err != nil {
		h.writeStoreError(w, err)
		return
	}
	defer func() { _ = rc.Close() }()

	// Probe the first buffer before committing response headers so an
	// ErrCorrupt on the opening chunk surfaces cleanly with HTTP 500 and
	// CorruptAudioMessage without leaking any corrupt bytes.
	const probeSize = 64 * 1024
	probe := make([]byte, min(int64(probeSize), max(contentLen, 1)))
	n, readErr := io.ReadFull(rc, probe)
	if readErr != nil && !errors.Is(readErr, io.EOF) && !errors.Is(readErr, io.ErrUnexpectedEOF) {
		h.writeStoreError(w, readErr)
		return
	}

	writeAudioHeaders(w, info.Size, start, end, contentLen, isPartial)
	if n > 0 {
		if _, err := w.Write(probe[:n]); err != nil {
			return
		}
	}
	if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
		return
	}
	if _, err := io.Copy(w, rc); err != nil {
		// Headers are already committed; stop immediately without leaking
		// storage paths or unauthenticated bytes.
		h.logger.Warn("recordingstore: media stream aborted", "tenant_id", claims.TenantID.String(), "corrupt", errors.Is(err, ErrCorrupt))
	}
}

func (h *MediaHandler) writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		w.WriteHeader(http.StatusNotFound)
	case errors.Is(err, ErrCorrupt):
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, CorruptAudioMessage)
	default:
		http.Error(w, "recording temporarily unavailable", http.StatusServiceUnavailable)
	}
}

func writeAudioHeaders(w http.ResponseWriter, totalSize, start, end, contentLen int64, isPartial bool) {
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(contentLen, 10))
	if isPartial {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, totalSize))
		w.WriteHeader(http.StatusPartialContent)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// parseSingleRange parses a single HTTP Range: bytes=... header against
// totalSize. An empty header yields a full-object read (isPartial=false, ok=true).
func parseSingleRange(header string, totalSize int64) (br *ByteRange, start, end int64, isPartial, ok bool) {
	if strings.TrimSpace(header) == "" {
		return nil, 0, totalSize - 1, false, true
	}
	if totalSize <= 0 {
		return nil, 0, 0, false, false
	}
	spec, hasPrefix := strings.CutPrefix(strings.TrimSpace(header), "bytes=")
	if !hasPrefix || strings.Contains(spec, ",") {
		return nil, 0, 0, false, false
	}
	rawStart, rawEnd, hasDash := strings.Cut(spec, "-")
	if !hasDash {
		return nil, 0, 0, false, false
	}
	if rawStart == "" {
		// Suffix range: bytes=-N
		suffix, err := strconv.ParseInt(rawEnd, 10, 64)
		if err != nil || suffix <= 0 {
			return nil, 0, 0, false, false
		}
		if suffix > totalSize {
			suffix = totalSize
		}
		start = totalSize - suffix
		end = totalSize - 1
	} else {
		var err error
		start, err = strconv.ParseInt(rawStart, 10, 64)
		if err != nil || start < 0 || start >= totalSize {
			return nil, 0, 0, false, false
		}
		if rawEnd == "" {
			end = totalSize - 1
		} else {
			end, err = strconv.ParseInt(rawEnd, 10, 64)
			if err != nil || end < start {
				return nil, 0, 0, false, false
			}
			if end >= totalSize {
				end = totalSize - 1
			}
		}
	}
	return &ByteRange{Offset: start, Length: end - start + 1}, start, end, true, true
}
