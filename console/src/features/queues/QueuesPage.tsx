import { useState } from "react";
import { Alert } from "../../components/Alert";
import { ConfirmDialog } from "../../components/ConfirmDialog";
import { DataTable, type Column } from "../../components/DataTable";
import { PageHeader } from "../../components/PageHeader";
import { useToast } from "../../components/Toast";
import { usePermissions } from "../auth/permissions";
import { useExtensionDirectory } from "../extensions/adapter";
import { useFlows } from "../flows/adapter";
import { mailboxLabel, useMailboxes } from "../voicemail/adapter";
import { QueueInUse, describeFailure, useQueueChanges, useQueues, type QueueRow } from "./adapter";
import { AgentAdmin } from "./AgentAdmin";
import { MembersDialog } from "./MembersDialog";
import { QueueDialog, strategyLabels } from "./QueueDialog";
import { QueueStatusPanel } from "./QueueStatusPanel";

const description = "Queues hold callers on music and offer them to their members. Members, order and penalty decide who is offered a call first.";

// Queues are read by administrators and supervisors (pbx.queue.read) and
// changed by administrators (pbx.queue.write). Anyone else reaching /queues
// is told why, and no queue request is sent: the queries live in
// QueuesScreen, which is never mounted for them.
export function QueuesPage() {
  const { readsQueues } = usePermissions();
  if (readsQueues) return <QueuesScreen />;
  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader title="Queues" description={description} />
      <p>Viewing queues needs administrator or supervisor rights. Ask a tenant administrator for access.</p>
    </section>
  );
}

// inUseLines says what still uses a queue being deleted, so the
// administrator knows what to change first.
function inUseLines(err: QueueInUse): string[] {
  const lines: string[] = [];
  if (err.flows.length > 0) lines.push(`Used by: ${err.flows.join(", ")}.`);
  if (err.queues.length > 0) lines.push(`Other queues send callers here: ${err.queues.join(", ")}.`);
  if (err.waitingCallers > 0) lines.push(err.waitingCallers === 1 ? "1 caller is waiting." : `${String(err.waitingCallers)} callers are waiting.`);
  return lines.length > 0 ? lines : ["Something still uses this queue."];
}

type Open = { kind: "add" } | { kind: "edit"; id: string } | { kind: "members"; id: string } | { kind: "delete"; id: string };

function QueuesScreen() {
  const { canAdminister } = usePermissions();
  const queues = useQueues();
  const { create, update, remove } = useQueueChanges();
  const toast = useToast();
  const [open, setOpen] = useState<Open | null>(null);
  // reloads rebuilds the edit dialog from a fresh read after a stale save.
  const [reloads, setReloads] = useState(0);
  const [deleteFailure, setDeleteFailure] = useState<string[] | null>(null);
  const [busy, setBusy] = useState(false);

  // The destination pickers need the tenant's extensions, call flows and
  // mailboxes; only an administrator edits, so only an administrator reads them.
  const extensions = useExtensionDirectory(canAdminister);
  const flows = useFlows(canAdminister);
  const mailboxes = useMailboxes(0, 200, canAdminister);
  const lookupsReady = !extensions.isPending && !flows.isPending && !mailboxes.isPending;

  const rows = queues.data ?? [];
  const lookups = {
    extensions: (extensions.data ?? []).map((x) => ({ id: x.id, label: x.number })),
    flows: (flows.data ?? []).map((f) => ({ id: f.id, label: f.name })),
    queues: rows.map((q) => ({ id: q.id, label: q.settings.name })),
    mailboxes: (mailboxes.data ?? []).map((m) => ({ id: m.id, label: mailboxLabel(m) })),
  };
  const current = open && open.kind !== "add" ? rows.find((q) => q.id === open.id) : undefined;
  const close = () => { setOpen(null); setDeleteFailure(null); };

  const columns: Column<QueueRow>[] = [
    { key: "name", header: "Name", render: (q) => q.settings.name },
    { key: "number", header: "Number", render: (q) => q.settings.number || "—", numeric: true },
    { key: "strategy", header: "Strategy", render: (q) => strategyLabels[q.settings.strategy] },
    { key: "members", header: "Members", render: (q) => q.memberCount, numeric: true },
    { key: "state", header: "State", render: (q) => (q.settings.enabled ? "Enabled" : "Disabled") },
  ];

  async function confirmDelete(q: QueueRow) {
    setBusy(true);
    setDeleteFailure(null);
    try {
      await remove(q.id);
      toast.show(`Queue ${q.settings.name} deleted.`);
      close();
    } catch (err) {
      setDeleteFailure(err instanceof QueueInUse ? inUseLines(err) : [describeFailure(err)]);
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="page" aria-labelledby="page-title">
      <PageHeader
        title="Queues"
        description={description}
        action={canAdminister ? <button type="button" className="button button-primary" disabled={!lookupsReady} onClick={() => setOpen({ kind: "add" })}>Add queue</button> : undefined}
      />
      {queues.isPending ? <p role="status">Loading queues…</p> : null}
      {queues.isError ? <Alert tone="danger" title="Queues could not be loaded"><p>{queues.error.message}</p></Alert> : null}
      {canAdminister && extensions.isError ? <Alert tone="warning" title="Extensions could not be loaded"><p>A queue cannot send callers to an extension until they load.</p></Alert> : null}
      {queues.data ? (
        <DataTable
          caption="Queues of this tenant"
          captionHidden
          columns={columns}
          rows={rows}
          rowKey={(q) => q.id}
          rowActions={(q) => (
            <div className="row-actions">
              {canAdminister ? <button type="button" className="button" aria-label={`Edit ${q.settings.name}`} disabled={!lookupsReady} onClick={() => setOpen({ kind: "edit", id: q.id })}>Edit</button> : null}
              <button type="button" className="button" aria-label={`Members of ${q.settings.name}`} onClick={() => setOpen({ kind: "members", id: q.id })}>Members</button>
              {canAdminister ? <button type="button" className="button button-danger" aria-label={`Delete ${q.settings.name}`} onClick={() => setOpen({ kind: "delete", id: q.id })}>Delete</button> : null}
            </div>
          )}
          empty={<p>No queues yet.</p>}
        />
      ) : null}

      <QueueStatusPanel />

      {open?.kind === "add" ? (
        <QueueDialog
          key="add"
          queue={null}
          {...lookups}
          onClose={close}
          onSave={async (settings) => {
            await create(settings);
            toast.show(`Queue ${settings.name} created.`);
            close();
          }}
        />
      ) : null}
      {open?.kind === "edit" && current ? (
        <QueueDialog
          key={`${current.id}-${String(reloads)}`}
          queue={current}
          {...lookups}
          onClose={close}
          onSave={async (settings) => {
            await update({ id: current.id, etag: current.etag, settings });
            toast.show(`Queue ${settings.name} saved.`);
            close();
          }}
          onReload={async () => {
            await queues.refetch();
            setReloads((n) => n + 1);
          }}
        />
      ) : null}
      {open?.kind === "members" && current ? (
        <MembersDialog queueId={current.id} queueName={current.settings.name} canEdit={canAdminister} onClose={close} />
      ) : null}
      {open?.kind === "delete" && current ? (
        <ConfirmDialog
          open
          destructive
          busy={busy}
          title={`Delete queue ${current.settings.name}?`}
          confirmLabel="Delete queue"
          onCancel={close}
          onConfirm={() => void confirmDelete(current)}
        >
          <p>Its members stay agents of their other queues. Callers waiting here, or flows and queues that send callers here, block the delete.</p>
          {deleteFailure ? (
            <Alert tone="danger" title="This queue cannot be deleted">
              {deleteFailure.map((line) => <p key={line}>{line}</p>)}
            </Alert>
          ) : null}
        </ConfirmDialog>
      ) : null}

      {canAdminister ? <AgentAdmin /> : null}
    </section>
  );
}
