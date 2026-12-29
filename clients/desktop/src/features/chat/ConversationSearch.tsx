import { useEffect, useLayoutEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { createPortal } from 'react-dom';
import { ChevronDown, ChevronUp, Search, X } from 'lucide-react';
import { Button, IconButton } from '../../design-system/Button';
import { request, type EngineEvent, type EventPage, type Session } from '../../engine';
import { PAGE_SIZE, serializeHistory } from '../pagination/pagination';
import { retryRead } from '../pagination/retryRead';
import { prependHistory } from './sessionState';
import { conversationRanges, paintMatches, revealMatch } from './conversationHighlights';
import './conversationSearch.css';

type Hit = { id: string; index: number; count: number };
type Position = { id: string; offset: number };
const panels = '.main-panel, .side-chat-panel, .klm-agent-chat, .klm-session-overlay, .focus-floating-window, .mobile-session-chat-sheet';
const headers = '.header-actions, .side-chat-header, .agent-chat-actions, .klm-overlay-actions, .focus-floating-actions, .bottom-sheet-heading';

function useShortcut(root: RefObject<HTMLElement | null>, header: Element | null, show: () => void, close: (() => void) | undefined) {
  useEffect(() => {
    const panel = root.current?.closest(panels);
    if (!panel || !header) return;
    const keydown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || panel.closest('[inert]') || !root.current?.getClientRects().length) return;
      const target = event.target instanceof Element ? event.target : null;
      if (target?.closest('dialog') && target.closest('dialog') !== panel) return;
      const active = target?.closest(panels) ?? document.querySelector('.side-chat-panel--full, .klm-session-overlay, .klm-agent-chat:not([hidden])') ?? document.querySelector('.main-panel');
      if (active !== panel) return;
      if ((event.ctrlKey || event.metaKey) && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'f') {
        event.preventDefault();
        show();
      } else if (event.key === 'Escape' && close && !target?.closest('[aria-expanded="true"], [role="menu"]')) {
        event.preventDefault();
        event.stopPropagation(); // Do not also close a full-width side panel.
        close();
      }
    };
    document.addEventListener('keydown', keydown, true);
    return () => document.removeEventListener('keydown', keydown, true);
  }, [root, header, show, close]);
}

// Only materialize an oversized event for the selected result. Every chunk is
// bound to the same digest; never splice a newer edit into an older message.
async function readMessage(base: string, event: EngineEvent, signal: AbortSignal) {
  const content = event.content!;
  const decoder = new TextDecoder('utf-8', { fatal: true });
  let json = '';
  for (let offset = 0; offset < content.bytes;) {
    const url = `${base}/content?ordinal=${content.ordinal}&digest=${encodeURIComponent(content.digest)}&offset=${offset}`;
    const part = await request<{ data: string; nextOffset: number }>(url, 'GET', undefined, 15000, signal);
    if (part.nextOffset <= offset || part.nextOffset > content.bytes) throw new Error('Invalid content offset.');
    json += decoder.decode(Uint8Array.from(atob(part.data), char => char.charCodeAt(0)), { stream: true });
    offset = part.nextOffset;
  }
  const result: EngineEvent = JSON.parse(json + decoder.decode());
  if (result.id !== event.id || result.type !== event.type) throw new Error('Message changed.');
  return result;
}

export function useConversationSearch(session: Session, root: RefObject<HTMLDivElement | null>) {
  const [header, setHeader] = useState<Element | null>(null);
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [hits, setHits] = useState<Hit[]>();
  const [position, setPosition] = useState<Position>();
  const [reading, setReading] = useState<Session>();
  const [error, setError] = useState('');
  const input = useRef<HTMLInputElement>(null);
  const revealed = useRef<Position>(undefined);
  const pending = useRef<AbortController>(undefined);
  const base = `/api/sessions/${encodeURIComponent(session.id)}`;
  const side = session.role === 'side_agent';
  const start = (reading ?? session).history?.startIndex ?? 0;
  const events = useMemo(() => reading?.events.map((event, i) => {
    const live = session.events[start + i - (session.history?.startIndex ?? 0)];
    return live?.id === event.id && !live.content ? live : event;
  }) ?? session.events, [reading, session.events, start, session.history?.startIndex]);

  useLayoutEffect(() => {
    const panel = root.current?.closest(panels);
    if (session.role !== 'subagent' && panel && !root.current?.closest('.klm-overlay-background')) setHeader(panel.querySelector(headers));
  }, [session.id]);
  function show() {
    setOpen(true);
    input.current?.focus();
    input.current?.select();
  }
  function change(value: string) {
    pending.current?.abort();
    setQuery(value); setHits(undefined); setPosition(undefined); setError('');
  }
  function close() {
    change(''); setOpen(false);
    root.current?.focus({ preventScroll: true });
  }
  useShortcut(root, header, show, open ? close : undefined);
  useEffect(() => () => pending.current?.abort(), []);

  // A scoped SSE invalidation can affect records outside this viewer's window.
  const refresh = useRef<() => void>(() => {});
  useEffect(() => { refresh.current(); }, [session.updatedAt, session.history?.total]);
  useEffect(() => {
    if (!query.trim()) return;
    const controller = new AbortController();
    const { signal } = controller;
    let busy = false; let dirty = false;
    let timer: number | undefined;
    async function run() {
      timer = undefined; busy = true;
      try {
        const data = await retryRead(() => request<{ sessionId: string; matches: Hit[] }>(`${base}/search?q=${encodeURIComponent(query)}`, 'GET', undefined, 15000, signal), signal);
        if (!signal.aborted && data.sessionId === session.id) {
          setHits(data.matches.map(hit => ({ ...hit, index: Number(hit.index) })));
          setError(previous => previous === 'Search failed' ? '' : previous);
        }
      } catch { if (!signal.aborted) setError('Search failed'); }
      finally {
        busy = false;
        if (dirty && !signal.aborted) { dirty = false; schedule(); }
      }
    }
    function schedule() {
      if (busy) dirty = true;
      else if (timer === undefined) timer = window.setTimeout(run, 300);
    }
    refresh.current = schedule;
    schedule();
    return () => { refresh.current = () => {}; clearTimeout(timer); controller.abort(); };
  }, [base, query]);

  async function loadWindow({ id, index }: Hit) {
    pending.current?.abort();
    const controller = pending.current = new AbortController();
    setError('');
    try {
      const { signal } = controller;
      const cursor = index < 13 ? `before=${index + 1}` : `after=${index - 13}`;
      const page = await serializeHistory(session.id, () => retryRead(() => request<EventPage>(`${base}/history?${cursor}&limit=${PAGE_SIZE}`, 'GET', undefined, 15000, signal), signal));
      if (signal.aborted || page.sessionId !== session.id) return;
      const { events, startIndex, revision, nextCursor, afterCursor, hasMore, hasNewer, total } = page;
      const event = events?.[index - startIndex];
      if (!events || !event || event.id !== id) throw new Error('Message changed.');
      if (event.content) events[index - startIndex] = await readMessage(base, event, signal);
      if (!signal.aborted) setReading({ ...session, events, history: { startIndex, revision, nextCursor, afterCursor, hasMore, hasNewer, total } });
    } catch { if (!controller.signal.aborted) setError('Load failed'); }
  }

  // Only navigate for a new selection. An SSE append must not re-center the
  // current occurrence after the user has scrolled away from it.
  const target = hits?.find(hit => hit.id === position?.id);
  const needsWindow = target && !events.some(event => event.id === target.id && !event.content);
  useEffect(() => {
    if (!target || !needsWindow) return;
    revealed.current = undefined;
    if (session.events.some(event => event.id === target.id && !event.content)) setReading(undefined);
    else void loadWindow(target);
    return () => pending.current?.abort();
  }, [position, target?.index, needsWindow]);

  useLayoutEffect(() => {
    if (!root.current) return;
    if (!hits || !query.trim()) return;
    const ranges = conversationRanges(root.current, query);
    // The rendered page owns its counts, including fresh streaming text and
    // phrases split across inline Markdown nodes. Keep unloaded hits by index.
    const next = hits.filter(hit => !ranges.has(hit.id));
    const candidates = new Set(hits.map(hit => hit.id));
    events.forEach((event, i) => {
      // The parent consultation can be outside the current page.
      if (event.consultationId && !candidates.has(event.id)) { ranges.delete(event.id); return; }
      const count = ranges.get(event.id)?.length;
      if (count) next.push({ id: event.id, index: start + i, count });
    });
    next.sort((a, b) => a.index - b.index);
    if (next.length !== hits.length || next.some((hit, i) => hit.id !== hits[i].id || hit.count !== hits[i].count)) setHits(next);
    const selected = next.find(hit => hit.id === position?.id);
    if (!selected || !position || position.offset >= selected.count) {
      const hit = selected ?? next.at(-1);
      if (hit || position) setPosition(hit && { id: hit.id, offset: hit.count - 1 });
      return;
    }
    const current = ranges.get(position.id)?.[position.offset];
    if (current && position !== revealed.current) {
      revealMatch(root.current, current);
      revealed.current = position;
    }
    return paintMatches(ranges, current);
  }, [hits, events, start, position, query, reading]);

  const total = hits?.reduce((sum, hit) => sum + hit.count, 0) ?? 0;
  const index = hits?.findIndex(hit => hit.id === position?.id) ?? -1;
  const number = hits && position ? hits.slice(0, index).reduce((sum, hit) => sum + hit.count, 0) + position.offset + 1 : 0;
  function move(step: number) {
    if (!hits || !position || index < 0) return;
    pending.current?.abort(); setError('');
    const offset = position.offset + step;
    if (offset >= 0 && offset < hits[index].count) setPosition({ ...position, offset });
    else {
      const hit = hits[(index + step + hits.length) % hits.length];
      setPosition({ id: hit.id, offset: step > 0 ? 0 : hit.count - 1 });
    }
  }

  function latest() {
    close(); setReading(undefined);
    requestAnimationFrame(() => { if (root.current) root.current.scrollTop = root.current.scrollHeight; });
  }
  const bar = open && <div role="search" aria-label={side ? 'Side conversation' : 'Conversation'} className="conversation-search">
    <input ref={input} autoFocus aria-label="Find in conversation" placeholder="Find in conversation" value={query} spellCheck={false} enterKeyHint="search"
      onChange={event => change(event.target.value)} onKeyDown={event => {
        if (event.key === 'Enter' && !event.nativeEvent.isComposing) { event.preventDefault(); move(event.shiftKey ? -1 : 1); }
      }} />
    <span role="status">{error || (!query.trim() ? '' : !hits ? 'Searching…' : total ? `${number} / ${total}` : 'No results')}</span>
    <IconButton label="Previous match" disabled={!total} onClick={() => move(-1)}><ChevronUp /></IconButton>
    <IconButton label="Next match" disabled={!total} onClick={() => move(1)}><ChevronDown /></IconButton>
    <IconButton label="Close search" onClick={close}><X /></IconButton>
  </div>;
  const controls = reading && <div className="conversation-window"><Button size="sm" onClick={latest}>Back to chat</Button></div>;
  const button = header && createPortal(<IconButton label="Search conversation" className="conversation-search-trigger" aria-pressed={open} aria-keyshortcuts="Control+f Meta+f" onClick={show}><Search /></IconButton>, header);
  function pageWindow(page: EventPage) {
    setReading(previous => previous && prependHistory([previous], page)[0]);
  }
  function updateEvent(event: EngineEvent) {
    setReading(previous => previous && { ...previous, events: previous.events.map(item => item.id === event.id ? event : item) });
  }
  return { open, button, bar, reading, events, controls, updateEvent, pageWindow };
}
