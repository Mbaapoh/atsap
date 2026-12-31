import { useId, useState } from "react";
import { Alert } from "../../components/Alert";
import { DataTable, type Column } from "../../components/DataTable";
import { PAGE_SIZE, Pager } from "../../components/Pager";
import { useToast } from "../../components/Toast";
import { useSession } from "../auth/adapter";
import { useMailboxes, useVoicemailChanges, type MailboxView, type PinState } from "./adapter";
import { MailboxDialog } from "./MailboxDialog";
import { MessagesPanel } from "./MessagesPanel";
import { PinDialog } from "./PinDialog";

const pinWords: Record<PinState, string> = { set: "Set", unset: "Not set", locked: "Locked" };

type Open = { kind: "edit"; id: string } | { kind: "pin"; id: string } | { kind: "messages"; id: string };

// MailboxAdmin is the administrator's list of every mailbox (design D10):
// number, owner, counts, state, limits and PIN, with edit, PIN reset and
// message inspection (Listen with audit reason for non-owned mailboxes).
export function MailboxAdmin() {
  const headingId = useId();
  const session = useSession();
  const callerId = session.access?.principalId ?? "";
  const [page, setPage] = useState(0);
  const mailboxes = useMailboxes(page * PAGE_SIZE, PAGE_SIZE);
  const { update, setPin } = useVoicemailChanges();
  const toast = useToast();
  const [open, setOpen] = useState<Open | null>(null);
  const rows = mailboxes.data ?? [];
  const current = open ? rows.find((x) => x.id === open.id) : undefined;
  const close = () => setOpen(null);

  const columns: Column<MailboxView>[] = [
    { key: "number", header: "Number", render: (x) => x.number, numeric: true },
    { key: "name", header: "Name", render: (x) => x.name },
    { key: "owner", header: "Owner", render: (x) => x.ownerName || "Unassigned" },
    { key: "new", header: "New", render: (x) => x.newCount, numeric: true },
    { key: "saved", header: "Saved", render: (x) => x.savedCount, numeric: true },
    { key: "state", header: "State", render: (x) => (x.enabled ? "Enabled" : "Disabled") },
    { key: "limits", header: "Limits", render: (x) => `${String(x.maxMessages)} messages, ${String(x.maxMessageSeconds)} s` },
    { key: "pin", header: "Phone PIN", render: (x) => pinWords[x.pin] },
  ];

  return (
    <section className="page-section" aria-labelledby={headingId}>
      <h2 id={headingId}>Mailboxes</h2>
      {mailboxes.isPending ? <p role="status">Loading mailboxes…</p> : null}
      {mailboxes.isError ? <Alert tone="danger" title="Mailboxes could not be loaded"><p>{mailboxes.error.message}</p></Alert> : null}
      {mailboxes.data ? (
        <>
          <DataTable
            caption="Mailboxes of this tenant"
            captionHidden
            columns={columns}
            rows={rows}
            rowKey={(x) => x.id}
            rowActions={(x) => (
              <div className="row-actions">
                <button type="button" className="button" aria-label={`Messages for ${x.number}`} onClick={() => setOpen({ kind: "messages", id: x.id })}>Messages</button>
                <button type="button" className="button" aria-label={`Edit ${x.number}`} onClick={() => setOpen({ kind: "edit", id: x.id })}>Edit</button>
                <button type="button" className="button" aria-label={`Set PIN for ${x.number}`} onClick={() => setOpen({ kind: "pin", id: x.id })}>Set PIN</button>
              </div>
            )}
            empty={<p>No mailboxes yet. Every extension gets one.</p>}
          />
          <Pager page={page} rowCount={rows.length} onPage={setPage} label="Mailbox pages" />
        </>
      ) : null}

      {open?.kind === "messages" && current ? (
        <MessagesPanel
          key={`admin-msgs:${current.id}`}
          mailbox={current}
          isOwner={current.ownerId !== "" && current.ownerId === callerId}
          onClose={close}
        />
      ) : null}

      {open?.kind === "edit" && current ? (
        <MailboxDialog
          mailbox={current}
          onClose={close}
          onSave={async (patch) => {
            await update({ id: current.id, patch });
            toast.show(`Mailbox ${current.number} saved.`);
            close();
          }}
        />
      ) : null}
      {open?.kind === "pin" && current ? (
        <PinDialog
          mailbox={current}
          reset
          onClose={close}
          onSave={async (pin) => {
            await setPin({ extensionId: current.extensionId, pin });
            toast.show(`Phone PIN for ${current.number} saved.`);
            close();
          }}
        />
      ) : null}
    </section>
  );
}
