import { useEffect, useLayoutEffect, useRef, type ReactNode } from 'react';
import { type EventPage, type Session, type SessionResponse } from '../../engine';
import { followHistory } from '../pagination/pagination';
import { ConversationEvents } from './ConversationEvents';
import { useConversationSearch } from './ConversationSearch';
import { HistoryLoader } from './HistoryLoader';
import { PendingRequestPages } from './PendingRequestPages';

export function ConversationHistory({ session, subagents, working, label, empty, onSnapshot, onHistory, onEventChange, onAskSide, onOpenSubagent }: {
  session: Session;
  subagents?: Session[];
  working: boolean;
  label: string;
  empty?: ReactNode;
  onSnapshot: (session: SessionResponse) => void;
  onHistory: (page: EventPage) => void;
  onEventChange?: (sessionId: string, event: import('../../engine').EngineEvent) => void;
  onAskSide?: (messageId: string, passage: string) => void;
  onOpenSubagent?: (sessionId: string) => void;
}) {
  const history = useRef<HTMLDivElement>(null);
  const following = useRef(true);
  const viewer = useRef({});
  const search = useConversationSearch(session, history);
  const visible = search.reading ? { ...session, history: search.reading.history, events: search.events, status: 'idle' as const } : session;
  const onPage = search.reading ? search.pageWindow : onHistory;
  const paused = search.open || !!search.reading;
  useLayoutEffect(() => { following.current = !session.history?.hasNewer; if (history.current) history.current.scrollTop = history.current.scrollHeight; }, [session.id]);
  useEffect(() => {
    if (search.reading) return;
    const element = history.current;
    const paging = () => { following.current = false; followHistory(session.id, viewer.current, false); };
    element?.addEventListener('klm:history-paging', paging);
    return () => { element?.removeEventListener('klm:history-paging', paging); followHistory(session.id, viewer.current); };
  }, [session.id, !!search.reading]);
  useLayoutEffect(() => {
    followHistory(session.id, viewer.current, search.reading ? undefined : !search.open && following.current);
  }, [session.id, search.open, !!search.reading]);
  useLayoutEffect(() => {
    if (!paused && following.current && history.current) history.current.scrollTo({ top: history.current.scrollHeight });
  }, [session.updatedAt, session.history?.total, !!session.history, working]);
  return <>{search.button}{search.bar}<div className="chat-history" ref={history} role="log" tabIndex={0} aria-label={label} aria-live="polite" style={{ overflowAnchor: 'none' }} onScroll={event => {
    if (search.reading) return;
    const element = event.currentTarget;
    following.current = !session.history?.hasNewer && element.scrollHeight - element.scrollTop - element.clientHeight < 24;
    followHistory(session.id, viewer.current, !search.open && following.current);
  }}>
    <HistoryLoader key={`history-loader/${session.id}/${!!search.reading}`} session={visible} onPage={onPage} paused={search.open} />
    {!visible.history && !visible.events.length
      ? <p className="muted" role="status">Loading history...</p>
      : visible.events.length || working
        ? <ConversationEvents key={`conversation-events/${session.id}`} session={visible} subagents={subagents} working={!search.reading && working} onSnapshot={onSnapshot} onEventChange={search.reading && onEventChange ? (id, event) => { search.updateEvent(event); onEventChange(id, event); } : onEventChange} onAskSide={onAskSide} onOpenSubagent={onOpenSubagent} />
         : empty}
    <HistoryLoader key={`newer/${session.id}/${!!search.reading}`} session={visible} onPage={onPage} direction="after" paused={search.open} />
    {session.role !== 'subagent' && <PendingRequestPages key={`pending/${session.id}`} session={session} onSnapshot={onSnapshot} />}
  </div>{search.controls}</>;
}
