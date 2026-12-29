import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';
import { X } from 'lucide-react';
import { Button, IconButton } from '../../design-system/Button';
import { request, type ConversationGraphState } from '../../engine';
import { PlanReader } from './PlanReader';

type SavedRun = {
  id: string; conversationId: string; graphId: string; activityId: string; status: string; endedAt: string;
  result: { kind: string; choice?: { id: string; origin: string }; output?: Record<string, string>; error?: string };
  submission?: { nodeId: string; activationId: string; acceptedAt: string; payload: Record<string, string> };
  processing?: { status: string; code: string; attempts: string; blockedAt: string; reviewedAt: string };
};

export function GraphResultButton({ sessionId, runId, onReview }: {
  sessionId: string; runId: string; onReview?: (state: ConversationGraphState) => void;
}) {
  const dialog = useRef<HTMLDialogElement>(null);
  const [open, setOpen] = useState(false);
  const [run, setRun] = useState<SavedRun>();
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const [reading, setReading] = useState<{ title: string; text: string }>();
  useEffect(() => {
    if (!open) return;
    dialog.current?.showModal();
    const controller = new AbortController();
    setError(''); setRun(undefined);
    request<SavedRun>(`/api/graph-runs/${encodeURIComponent(runId)}`, 'GET', undefined, 15000, controller.signal).then(value => {
      if (value.id !== runId || value.conversationId !== sessionId || !value.result) throw new Error('Saved result unavailable.');
      if (!controller.signal.aborted) setRun(value);
    }).catch(cause => { if (!controller.signal.aborted) setError(cause.message); });
    return () => controller.abort();
  }, [open, runId, sessionId]);

  async function review() {
    if (!onReview || saving) return;
    setSaving(true); setError('');
    try {
      const state = await request<ConversationGraphState>(`/api/sessions/${encodeURIComponent(sessionId)}/graph/runs/${encodeURIComponent(runId)}/review`, 'POST', {});
      onReview(state); setOpen(false);
    } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not record manual review.'); }
    finally { setSaving(false); }
  }

  function field(key: string, value: string) {
    return <div key={key}><div className="graph-run-field-heading"><strong>{key}</strong>
      <Button size="sm" variant="ghost" disabled={!value.trim()} onClick={() => setReading({ title: key, text: value })}>Open reader</Button>
    </div><pre>{value}</pre></div>;
  }

  return <><Button size="sm" onClick={() => setOpen(true)}>View result</Button>
    {open && createPortal(<dialog ref={dialog} className="settings-dialog graph-result-dialog" aria-label="Graph result" onClose={() => setOpen(false)}>
      <header className="dialog-heading"><h2>Graph result</h2><IconButton label="Close graph result" onClick={() => dialog.current?.close()}><X /></IconButton></header>
      {error && <p role="alert" className="form-error">{error}</p>}
      {!run && !error && <p>Loading result…</p>}
      {run && <>
        <p><strong>{run.graphId}</strong> · {run.result.kind}{run.result.choice && <> · Choice: <code>{run.result.choice.id}</code></>}</p>
        {run.result.error && <p className="form-error">{run.result.error}</p>}
        <div className="graph-run-payload" tabIndex={0} role="region" aria-label="Saved output">
          {Object.entries(run.result.output ?? {}).map(([key, value]) => field(key, value))}
          {Object.entries(run.submission?.payload ?? {}).filter(([key, value]) => run.result.output?.[key] !== value).map(([key, value]) => field(`Submitted · ${key}`, value))}
        </div>
        {run.processing && <p>Chat processing: {run.processing.status}{run.processing.code && <> · Provider policy ({run.processing.code})</>}</p>}
        <details><summary>Details</summary><p>Run: {run.id}<br />Activity: {run.activityId}<br />Ended: {run.endedAt}
          {run.processing && <><br />Delivery attempts: {run.processing.attempts}</>}
          {run.processing?.blockedAt && <><br />Blocked: {run.processing.blockedAt}</>}
          {run.processing?.reviewedAt && <><br />Manual review: {run.processing.reviewedAt}</>}
          {run.submission && <><br />Node: {run.submission.nodeId}<br />Activation: {run.submission.activationId}<br />Accepted: {run.submission.acceptedAt}</>}</p></details>
        {onReview && run.processing?.status === 'blocked' && <>
          <p>Keep a link in chat and continue manually. No model request or graph restart.</p>
          <Button disabled={saving} onClick={() => void review()}>Continue manually</Button>
        </>}
      </>}
      {reading && <PlanReader {...reading} onClose={() => setReading(undefined)} />}
    </dialog>, document.body)}
  </>;
}
