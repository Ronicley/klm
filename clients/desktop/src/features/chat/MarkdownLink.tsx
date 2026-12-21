import { createContext, useContext, useEffect, useRef, useState } from 'react';
import { invoke } from '@tauri-apps/api/core';
import { defaultUrlTransform } from 'react-markdown';
import { request } from '../../engine';
import { IS_DESKTOP } from '../../platform';
import { PlanReader } from '../graphs/PlanReader';

export const FileLinkContext = createContext({ sessionId: '', path: '' });

export function markdownUrl(href: string): string {
  // A drive letter looks like a URL scheme. Keep it a local path, never a protocol.
  const local = href.replace(/^file:\/\/\//i, '').replace(/%5C/gi, '/');
  if (/^[a-z]:\/[^?#]+\.(md|markdown|mdown)(?:[?#]|$)/i.test(local)) return `/${local}`;
  return defaultUrlTransform(href);
}

export function linkedFilePath(href: string, sourcePath = ''): string | null {
  if (!href || href.startsWith('#')) return null;
  try {
    const base = new URL(`/${sourcePath}`, window.location.origin);
    const url = new URL(href, base);
    if (!['http:', 'https:'].includes(url.protocol) || url.username || url.password) return null;
    if (url.origin !== window.location.origin && url.hostname !== 'tauri.localhost') return null;
    const path = decodeURIComponent(url.pathname).slice(1);
    return path && !path.startsWith('api/') && /\.[a-z0-9]+$/i.test(path) ? path : null;
  } catch { return null; }
}

export function MarkdownLink({ href, children }: React.ComponentProps<'a'>) {
  const source = useContext(FileLinkContext);
  const path = source.sessionId && href ? linkedFilePath(href, source.path) : null;
  const controller = useRef<AbortController | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [file, setFile] = useState<{ text: string } | null>(null);
  useEffect(() => {
    setFile(null); setBusy(false); setError('');
    return () => controller.current?.abort();
  }, [source.sessionId, path]);

  async function openFile(messageId?: string) {
    controller.current?.abort();
    const load = new AbortController(); controller.current = load;
    setBusy(true); setError('');
    try {
      const event = messageId && /^[a-z]:\//i.test(path!) ? `&eventId=${encodeURIComponent(messageId)}` : '';
      const result = await request<{ text: string }>(`/api/sessions/${encodeURIComponent(source.sessionId)}/file?path=${encodeURIComponent(path!)}${event}`, 'GET', undefined, 15000, load.signal);
      if (!load.signal.aborted) setFile(result);
    } catch (cause) {
      if (!load.signal.aborted) setError(cause instanceof Error ? cause.message : 'Could not read file. Click the link to retry.');
    } finally { if (!load.signal.aborted) setBusy(false); }
  }

  return <><a href={href || undefined} target={path || href?.startsWith('#') ? undefined : '_blank'} rel="noopener noreferrer" aria-busy={busy || undefined} onClick={event => {
    if (path) { event.preventDefault(); void openFile(event.currentTarget.closest<HTMLElement>('[data-message-id]')?.dataset.messageId); return; }
    if (!IS_DESKTOP || !href || href.startsWith('#')) return;
    event.preventDefault(); setError('');
    void invoke('open_external_url', { url: new URL(href, window.location.href).href }).catch(() => setError('Could not open link. Try again.'));
  }}>{children}</a>{busy && <span role="status"> Loading file...</span>}{error && <span role="alert"> {error}</span>}
    {file && path && <FileLinkContext.Provider value={{ sessionId: source.sessionId, path }}><PlanReader title={path} text={file.text} initialMode={/\.(md|markdown|mdown)$/i.test(path) ? 'reading' : 'plain'} onClose={() => setFile(null)} /></FileLinkContext.Provider>}
  </>;
}
