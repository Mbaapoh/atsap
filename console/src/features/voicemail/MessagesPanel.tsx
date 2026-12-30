import { useId, useState } from "react";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { DataTable, type Column } from "../../components/DataTable";
import { useToast } from "../../components/Toast";
import {
  asRefusal,
  CORRUPT_AUDIO_TEXT,
  formatCaller,
  formatDuration,
  useVoicemailMessageActions,
  useVoicemailMessages,
  type MailboxView,
  type PlaybackGrant,
  type VoicemailFolderView,
  type VoicemailMessageView,
} from "./adapter";
import { ListenReasonDialog } from "./ListenReasonDialog";

interface Props {
  mailbox: MailboxView;
  isOwner: boolean;
  onClose?: () => void;
  now?: () => number;
}

interface ActivePlayback {
  messageId: string;
  callerLabel: string;
  grant: PlaybackGrant;
  reason?: string;
  reminted: boolean;
  error: string | null;
}

function formatTime(d: Date | null): string {
  return d ? d.toLocaleString() : "—";
}

// MessagesPanel shows one mailbox's New and Saved voicemail messages
// (pbx-voicemail task 4.5, design D10): tabs, inline <audio> player with
// automatic URL re-mint on expiry, Save/Mark new, Delete with confirmation,
// and an administrator's Listen-with-reason dialog for someone else's mailbox.
export function MessagesPanel({ mailbox, isOwner, onClose, now = () => Date.now() }: Props) {
  const headingId = useId();
  const [folder, setFolder] = useState<VoicemailFolderView>("new");
  const messages = useVoicemailMessages(mailbox.id, folder);
  const { mintPlaybackUrl, markMessages, deleteMessages } = useVoicemailMessageActions();
  const toast = useToast();

  const [playback, setPlayback] = useState<ActivePlayback | null>(null);
  const [listenTarget, setListenTarget] = useState<VoicemailMessageView | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<VoicemailMessageView | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [busyId, setBusyId] = useState<string | null>(null);

  async function startPlayback(msg: VoicemailMessageView, reason?: string) {
    setActionError(null);
    setBusyId(msg.id);
    try {
      const grant = await mintPlaybackUrl({ messageId: msg.id, reason });
      setPlayback({
        messageId: msg.id,
        callerLabel: formatCaller(msg),
        grant,
        reason,
        reminted: false,
        error: null,
      });
    } catch (err) {
      if (reason !== undefined) throw err;
      setActionError(asRefusal(err).message);
    } finally {
      setBusyId(null);
    }
  }

  async function handlePlayClick(msg: VoicemailMessageView) {
    if (!isOwner) {
      setListenTarget(msg);
      return;
    }
    await startPlayback(msg);
  }

  async function handleAudioError() {
    if (!playback) return;
    const expired = playback.grant.expiresAt !== null && now() >= playback.grant.expiresAt.getTime();
    if (expired && !playback.reminted) {
      try {
        const fresh = await mintPlaybackUrl({ messageId: playback.messageId, reason: playback.reason });
        setPlayback((prev) => (prev && prev.messageId === playback.messageId ? { ...prev, grant: fresh, reminted: true, error: null } : prev));
        return;
      } catch {
        // Fall through to audio error message below.
      }
    }
    setPlayback((prev) => (prev ? { ...prev, error: CORRUPT_AUDIO_TEXT } : prev));
  }

  async function handleMark(msg: VoicemailMessageView, nextFolder: VoicemailFolderView) {
    setActionError(null);
    setBusyId(msg.id);
    try {
      await markMessages({ messageIds: [msg.id], folder: nextFolder });
      toast.show(nextFolder === "saved" ? "Message saved." : "Message marked new.");
    } catch (err) {
      setActionError(asRefusal(err).message);
    } finally {
      setBusyId(null);
    }
  }

  async function confirmDelete() {
    if (!deleteTarget) return;
    const target = deleteTarget;
    setActionError(null);
    setBusyId(target.id);
    try {
      await deleteMessages({ messageIds: [target.id] });
      if (playback?.messageId === target.id) setPlayback(null);
      setDeleteTarget(null);
      toast.show("Message deleted.");
    } catch (err) {
      setDeleteTarget(null);
      setActionError(asRefusal(err).message);
    } finally {
      setBusyId(null);
    }
  }

  const rows = messages.data ?? [];
  const columns: Column<VoicemailMessageView>[] = [
    { key: "caller", header: "Caller", render: (m) => formatCaller(m) },
    { key: "received", header: "Received", render: (m) => formatTime(m.receivedAt) },
    { key: "length", header: "Length", render: (m) => formatDuration(m.durationMs), numeric: true },
  ];

  return (
    <section className="page-section" aria-labelledby={headingId}>
      <div className="vm-panel-head">
        <h3 id={headingId}>{`Messages · ${mailbox.number} ${mailbox.name}`}</h3>
        {onClose ? <button type="button" className="button" onClick={onClose}>Close messages</button> : null}
      </div>

      <div className="tabs" role="tablist" aria-label="Voicemail folders">
        <button
          type="button"
          role="tab"
          aria-selected={folder === "new"}
          className={folder === "new" ? "tab tab-active" : "tab"}
          onClick={() => setFolder("new")}
        >
          {`New (${String(mailbox.newCount)})`}
        </button>
        <button
          type="button"
          role="tab"
          aria-selected={folder === "saved"}
          className={folder === "saved" ? "tab tab-active" : "tab"}
          onClick={() => setFolder("saved")}
        >
          {`Saved (${String(mailbox.savedCount)})`}
        </button>
      </div>

      {actionError ? <Alert tone="danger" title={actionError} focusOnMount /> : null}

      {playback ? (
        <div className="vm-player" role="region" aria-label="Voicemail player">
          <p className="vm-player-label">{`Playing message from ${playback.callerLabel}`}</p>
          {playback.error ? (
            <Alert tone="danger" title={playback.error} focusOnMount />
          ) : (
            <audio
              key={playback.grant.url}
              controls
              src={playback.grant.url}
              aria-label={`Audio from ${playback.callerLabel}`}
              onError={() => void handleAudioError()}
            >
              <track kind="captions" />
            </audio>
          )}
        </div>
      ) : null}

      {messages.isPending ? <p role="status">Loading messages…</p> : null}
      {messages.isError ? <Alert tone="danger" title="Messages could not be loaded"><p>{messages.error.message}</p></Alert> : null}
      {messages.data ? (
        <DataTable
          caption={`${folder === "new" ? "New" : "Saved"} voicemail messages`}
          captionHidden
          columns={columns}
          rows={rows}
          rowKey={(m) => m.id}
          rowActions={(m) => {
            const busy = busyId === m.id;
            const caller = formatCaller(m);
            return (
              <div className="row-actions">
                <button
                  type="button"
                  className="button"
                  disabled={busy}
                  aria-label={isOwner ? `Play message from ${caller}` : `Listen to message from ${caller}`}
                  onClick={() => void handlePlayClick(m)}
                >
                  {isOwner ? "Play" : "Listen"}
                </button>
                {folder === "new" ? (
                  <button
                    type="button"
                    className="button"
                    disabled={busy}
                    aria-label={`Save message from ${caller}`}
                    onClick={() => void handleMark(m, "saved")}
                  >
                    Save
                  </button>
                ) : (
                  <button
                    type="button"
                    className="button"
                    disabled={busy}
                    aria-label={`Mark new message from ${caller}`}
                    onClick={() => void handleMark(m, "new")}
                  >
                    Mark new
                  </button>
                )}
                <button
                  type="button"
                  className="button button-danger"
                  disabled={busy}
                  aria-label={`Delete message from ${caller}`}
                  onClick={() => setDeleteTarget(m)}
                >
                  Delete
                </button>
              </div>
            );
          }}
          empty={<p>{folder === "new" ? "No new messages." : "No saved messages."}</p>}
        />
      ) : null}

      {listenTarget ? (
        <ListenReasonDialog
          callerLabel={formatCaller(listenTarget)}
          onClose={() => setListenTarget(null)}
          onListen={async (reason) => {
            await startPlayback(listenTarget, reason);
            setListenTarget(null);
          }}
        />
      ) : null}

      <ConfirmDialog
        open={deleteTarget !== null}
        title="Delete voicemail message?"
        confirmLabel="Delete message"
        destructive
        busy={deleteTarget !== null && busyId === deleteTarget.id}
        onCancel={() => setDeleteTarget(null)}
        onConfirm={() => void confirmDelete()}
      >
        {deleteTarget ? <p>{`Delete the message from ${formatCaller(deleteTarget)}? This cannot be undone.`}</p> : null}
      </ConfirmDialog>
    </section>
  );
}
