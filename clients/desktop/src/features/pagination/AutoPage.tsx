import { useEffect, useRef, useState } from 'react';
import { Button } from '../../design-system/Button';
import { useNearEdge } from './useNearEdge';

export function AutoPage({ hasMore, cursor, busy = false, error = '', revalidates = false, onLoad, onRetry = onLoad }: {
  hasMore: boolean; cursor: string | number; busy?: boolean; error?: string; revalidates?: boolean; onLoad: () => void; onRetry?: () => void;
}) {
  const target = useRef<HTMLDivElement>(null);
  const [retry, setRetry] = useState(0);
  const [failure, setFailure] = useState<{ cursor: string | number; message: string }>();
  // Only a reader that revalidates the failed page can clear its error in the background.
  useEffect(() => { if (error && !revalidates) setFailure({ cursor, message: error }); }, [error, cursor, revalidates]);
  const message = error || (!revalidates && failure?.cursor === cursor ? failure.message : '');
  useNearEdge(target, { enabled: hasMore, token: `${cursor}/${retry}`, busy, error: message, load: onLoad });
  return <div ref={target} style={{ minHeight: 1, flexShrink: 0 }}>
    {busy && <span className={revalidates ? 'sr-only' : 'muted'} role="status">Loading…</span>}
    {message && <p className="form-error" role="alert">{message} <Button size="sm" disabled={busy} onClick={() => { setFailure(undefined); setRetry(value => value + 1); onRetry(); }}>Retry</Button></p>}
  </div>;
}
