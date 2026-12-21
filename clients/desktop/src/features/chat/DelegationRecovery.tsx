import { useRef, useState } from 'react';
import { RotateCcw } from 'lucide-react';
import { Button } from '../../design-system/Button';
import { request, type SessionResponse } from '../../engine';
import { beginLocalActivity } from '../engines/localActivities';

export function DelegationRecovery({ sessionId, batchId, revision, interrupted = false, onRecovered }: {
  sessionId: string; batchId: string; revision: string; interrupted?: boolean; onRecovered: (value: SessionResponse) => void;
}) {
  const pending = useRef(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');

  async function recover() {
    if (pending.current) return;
    const finished = beginLocalActivity('Recovering session');
    pending.current = true; setBusy(true); setError('');
    try {
      onRecovered(await request<SessionResponse>(`/api/sessions/${encodeURIComponent(sessionId)}/delegation/batches/${encodeURIComponent(batchId)}/recover`, 'POST', { revision, acceptInterruption: interrupted }, 30000));
    } catch (cause) { setError(cause instanceof Error ? cause.message : 'Could not recover the session.'); }
    finally { pending.current = false; setBusy(false); finished(); }
  }

  return <section className="permission-card" aria-label="Session recovery" aria-busy={busy}>
    <div className="permission-heading"><RotateCcw aria-hidden="true" /><strong>{interrupted ? 'Subagent interrupted' : 'Subagent delivery unconfirmed'}</strong></div>
    <p className="permission-description">{interrupted ? 'Verify shutdown to continue in this session. Work is not confirmed complete; review existing changes before resuming. Subagents will not run again.' : 'Verify the saved result to continue in this session. Subagents will not run again.'}</p>
    <div className="permission-actions"><Button size="sm" variant="primary" disabled={busy} onClick={() => void recover()}>{busy ? 'Recovering...' : 'Recover session'}</Button></div>
    {error && <p className="form-error" role="alert">{error}</p>}
  </section>;
}
