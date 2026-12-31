import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { PageHeader } from "../../components/PageHeader";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import {
  asRefusal,
  CORRUPT_AUDIO_TEXT,
  EXPIRED_LINK_TEXT,
  formatCaller,
  formatDuration,
  shouldRemintPlayback,
  useOwnedMailboxes,
  useVoicemailMessage,
  useVoicemailMessageActions,
  type PlaybackGrant,
} from "./adapter";
import { ListenReasonDialog } from "./ListenReasonDialog";

// VoicemailMessagePage handles /voicemail/:id deep links from email notices
// (pbx-voicemail task 4.5, design D10). If the email link has expired, it
// shows "This link has expired; open Voicemail".
export function VoicemailMessagePage() {
  const { id = "" } = useParams();
  const navigate = useNavigate();
  const { selfVoicemail } = usePermissions();
  const owned = useOwnedMailboxes(selfVoicemail);
  const query = useVoicemailMessage(id);
  const { mintPlaybackUrl, markMessages, deleteMessages } = useVoicemailMessageActions();
  const toast = useToast();

  const [grant, setGrant] = useState<PlaybackGrant | null>(null);
  const [listenReason, setListenReason] = useState<string | undefined>(undefined);
  const [loaded, setLoaded] = useState(false);
  const [remintCount, setRemintCount] = useState(0);
  const [attempt, setAttempt] = useState(0);
  const [audioError, setAudioError] = useState<string | null>(null);
  const [listenOpen, setListenOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [actionError, setActionError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  if (query.isPending) {
    return (
      <section className="page" aria-labelledby="page-title">
        <PageHeader title="Voicemail message" />
        <p role="status">Loading message…</p>
      </section>
    );
  }

  if (query.isError) {
    return (
      <section className="page" aria-labelledby="page-title">
        <PageHeader title="Voicemail message" />
        <Alert tone="danger" title="Message could not be loaded" focusOnMount>
          <p>{query.error.message}</p>
          <p><Link to="/voicemail">Open Voicemail</Link></p>
        </Alert>
      </section>
    );
  }

  const msg = query.data;
  if (msg.linkExpired) {
    return (
      <section className="page" aria-labelledby="page-title">
        <PageHeader title="Voicemail message" />
        <Alert tone="warning" title={EXPIRED_LINK_TEXT} focusOnMount>
          <p><Link to="/voicemail">Open Voicemail</Link></p>
        </Alert>
      </section>
    );
  }

  const ownershipSettled = !selfVoicemail || !owned.isPending;
  const isOwner = (owned.data ?? []).some((m) => m.id === msg.mailboxId);
  const caller = formatCaller(msg);

  async function play(reason?: string) {
    setActionError(null);
    setAudioError(null);
    setBusy(true);
    try {
      const next = await mintPlaybackUrl({ messageId: msg.id, reason });
      setGrant(next);
      setListenReason(reason);
      setLoaded(false);
      setRemintCount(0);
      setAttempt(0);
    } catch (err) {
      if (reason !== undefined) throw err;
      setActionError(asRefusal(err).message);
    } finally {
      setBusy(false);
    }
  }

  function markAudioLoaded() {
    setLoaded(true);
  }

  async function onAudioError() {
    if (!grant) return;
    if (shouldRemintPlayback(grant, loaded, remintCount)) {
      try {
        const fresh = await mintPlaybackUrl({ messageId: msg.id, reason: listenReason });
        setGrant(fresh);
        setLoaded(false);
        setRemintCount((n) => n + 1);
        setAttempt((n) => n + 1);
        return;
      } catch {
        // Fall through to error message.
      }
    }
    setAudioError(CORRUPT_AUDIO_TEXT);
  }

  async function toggleFolder() {
    setActionError(null);
    setBusy(true);
    const next = msg.folder === "new" ? "saved" : "new";
    try {
      await markMessages({ messageIds: [msg.id], folder: next });
      toast.show(next === "saved" ? "Message saved." : "Message marked new.");
    } catch (err) {
      setActionError(asRefusal(err).message);
    } finally {
      setBusy(false);
    }
  }

  async function confirmDelete() {
    setActionError(null);
    setBusy(true);
    try {
      await deleteMessages({ messageIds: [msg.id] });
      toast.show("Message deleted.");
      void navigate("/voicemail", { replace: true });
    } catch (err) {
      setDeleteOpen(false);
      setActionError(asRefusal(err).message);
      setBusy(false);
    }
  }

  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader
        title="Voicemail message"
        description={`From ${caller}`}
        action={<Link to="/voicemail" className="button">Back to Voicemail</Link>}
      />
      {actionError ? <Alert tone="danger" title={actionError} focusOnMount /> : null}
      <dl className="facts">
        <div className="facts-row">
          <dt>Caller</dt>
          <dd>{caller}</dd>
        </div>
        <div className="facts-row">
          <dt>Received</dt>
          <dd>{msg.receivedAt ? msg.receivedAt.toLocaleString() : "—"}</dd>
        </div>
        <div className="facts-row">
          <dt>Length</dt>
          <dd>{formatDuration(msg.durationMs)}</dd>
        </div>
        <div className="facts-row">
          <dt>Folder</dt>
          <dd>{msg.folder === "new" ? "New" : "Saved"}</dd>
        </div>
      </dl>

      <div className="row-actions">
        {ownershipSettled ? (
          <button
            type="button"
            className="button button-primary"
            disabled={busy}
            onClick={() => (isOwner ? void play() : setListenOpen(true))}
          >
            {isOwner ? "Play" : "Listen"}
          </button>
        ) : null}
        <button type="button" className="button" disabled={busy} onClick={() => void toggleFolder()}>
          {msg.folder === "new" ? "Save" : "Mark new"}
        </button>
        <button type="button" className="button button-danger" disabled={busy} onClick={() => setDeleteOpen(true)}>
          Delete
        </button>
      </div>

      {grant ? (
        <div className="vm-player" role="region" aria-label="Voicemail player">
          {audioError ? (
            <Alert tone="danger" title={audioError} focusOnMount />
          ) : (
            <audio
              key={`${grant.url}#${String(attempt)}`}
              controls
              src={grant.url}
              aria-label={`Audio from ${caller}`}
              onCanPlay={markAudioLoaded}
              onLoadedData={markAudioLoaded}
              onError={() => void onAudioError()}
            >
              <track kind="captions" />
            </audio>
          )}
        </div>
      ) : null}

      {listenOpen ? (
        <ListenReasonDialog
          callerLabel={caller}
          onClose={() => setListenOpen(false)}
          onListen={async (reason) => {
            await play(reason);
            setListenOpen(false);
          }}
        />
      ) : null}

      <ConfirmDialog
        open={deleteOpen}
        title="Delete voicemail message?"
        confirmLabel="Delete message"
        destructive
        busy={busy}
        onCancel={() => setDeleteOpen(false)}
        onConfirm={() => void confirmDelete()}
      >
        <p>{`Delete the message from ${caller}? This cannot be undone.`}</p>
      </ConfirmDialog>
    </section>
  );
}
