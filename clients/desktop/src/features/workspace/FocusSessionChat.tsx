import { useEffect, type ReactNode } from 'react';
import { ArrowLeft } from 'lucide-react';
import { Button } from '../../design-system/Button';
import { getConversationGraph, type ConversationGraphState, type EngineEvent, type EventPage, type Session, type SessionResponse } from '../../engine';
import { ConversationHistory } from '../chat/ConversationHistory';
import { GraphPicker } from '../chat/GraphPicker';
import { type ComposerDraft, type SendMode } from '../chat/MessageComposer';
import { AgentMessageComposer as MessageComposer } from '../agents/AgentMessageComposer';
import { MessageQueue } from '../chat/MessageQueue';
import { GraphRequestPages } from '../chat/GraphRequestPages';
import { DelegationRequests } from '../chat/DelegationRequests';
import { ModelPicker } from '../chat/ModelPicker';
import { PendingSubmission, type LocalSubmission } from '../chat/PendingSubmission';
import { PermissionCard } from '../chat/PermissionCard';
import { QuestionCard } from '../chat/QuestionCard';
import { SessionStatusBar } from '../chat/SessionStatusBar';
import { SubagentView } from '../chat/SubagentView';
import { SessionNavigationProvider } from '../chat/SessionNavigation';
import { useAuthoringCatalog } from '../graphs/catalog';
import { graphListEntry } from '../graphs/files';
import { IS_MOBILE_HOST } from '../../platform';
import { subscribeScope } from '../chat/scopedConnection';

export function FocusSessionChat({ session, projectName, subagents, draft, pending, disconnected, error, submissions, onRestoreSubmission, onRetrySubmission, onSnapshot, onHistory, onEventChange, onDraftChange, onTranscription, onSend, onStop, onInterrupt, onModel, onGraph, onSelectGraph, selectingGraph, selectedGraphId, onOpenSubagent, activeSubagentId, onBackToSession, onOpenSession, generalControls, graphProgress, harnessUnavailable = false }: {
  session: Session; projectName: string; subagents: Session[]; draft: ComposerDraft; pending: boolean; disconnected: boolean; error?: string;
  submissions: LocalSubmission[]; onRestoreSubmission: (item: LocalSubmission) => void; onRetrySubmission: (item: LocalSubmission) => void;
  onSnapshot: (snapshot: SessionResponse) => void; onHistory: (page: EventPage) => void; onEventChange: (id: string, event: EngineEvent) => void;
  onDraftChange: (draft: ComposerDraft) => void; onTranscription: (text: string) => void; onSend: (draft: ComposerDraft, mode?: SendMode) => boolean; onStop: () => void;
  onInterrupt: (sessionId: string) => void;
  onModel: (model: string, effort: string) => Promise<boolean>; onGraph: (graph: ConversationGraphState) => void;
  onSelectGraph: (id: string) => void; selectingGraph: boolean; selectedGraphId: string; onOpenSubagent: (id: string) => void;
  generalControls?: ReactNode; graphProgress?: ReactNode; harnessUnavailable?: boolean;
  activeSubagentId: string; onBackToSession: () => void; onOpenSession: (session: Session) => void;
}) {
  const general = session.role === 'general_agent';
  const title = general ? 'KLM Agent' : session.title;
  const { catalog, error: catalogError, loading, reload } = useAuthoringCatalog(general ? '' : session.projectId);
  const running = session.status === 'running';
  const graphRun = session.graph?.run;
  useEffect(() => {
    if (general) return;
    let active = true; let pending = false; let again = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    async function refresh() {
      if (!active || document.hidden) return;
      if (pending) { again = true; return; }
      pending = true;
      try { const snapshot = await getConversationGraph(session.id); if (active) onGraph(snapshot); }
      catch { /* Existing graph/connection errors are rendered by the owning workspace. */ }
      finally { pending = false; if (again && active) { again = false; schedule(); } }
    }
    function schedule() { if (!timer) timer = setTimeout(() => { timer = undefined; void refresh(); }, 150); }
    const unsubscribe = subscribeScope('conversation', session.id, schedule);
    const visible = () => { if (!document.hidden) schedule(); };
    document.addEventListener('visibilitychange', visible);
    void refresh();
    return () => { active = false; clearTimeout(timer); unsubscribe(); document.removeEventListener('visibilitychange', visible); };
  }, [session.id, general, onGraph]);
  function refreshGraph() {
    void getConversationGraph(session.id).then(onGraph).catch(() => {});
  }
  const graphRequests = general ? [] : session.graph?.requests ?? [];
  const activeSubagent = subagents.find(child => child.id === activeSubagentId);
  const graphControl = general ? undefined : <GraphPicker graphs={catalog?.graphs.map(graphListEntry) ?? []} value={selectedGraphId} selectedName={catalog?.graphs.find(graph => graph.id === selectedGraphId)?.definition.name ?? (graphRun?.graphId === selectedGraphId ? graphRun.snapshot.definition.name : undefined)} running={!!graphRun?.active && graphRun.graphId === selectedGraphId} disabled={session.automation?.status === 'running' || selectingGraph || !session.graph} loading={loading} error={catalogError || catalog?.errors.join(' ')} onReload={() => void reload().catch(() => {})} onChange={onSelectGraph} />;
  return <SessionNavigationProvider onOpenSession={onOpenSession}>
    <div className="focus-session-chat" hidden={!!activeSubagentId}>
    <ConversationHistory key={session.id} session={session} subagents={subagents} working={running || submissions.some(item => item.status === 'sending')} label={`${title}${IS_MOBILE_HOST ? '' : ' floating'} conversation`} onSnapshot={onSnapshot} onHistory={onHistory} onEventChange={onEventChange} onOpenSubagent={onOpenSubagent} empty={<div className="empty-chat"><h2>What would you like to work on?</h2></div>} />
    {error && <div className="storage-error" role="alert">{error}</div>}
    <div className="composer-area">
      {(!!session.permissions?.length || !!session.questions?.length || graphRequests.length > 0) && <div className="permission-queue">
        {session.permissions?.map(permission => <PermissionCard key={permission.id} permission={permission} sessionId={session.id} projectName={projectName} onResolved={onSnapshot} />)}
        {session.questions?.map(question => <QuestionCard key={question.id} question={question} sessionId={session.id} onResolved={onSnapshot} />)}
        {graphRequests.map(item => {
          const origin = `${graphRun?.snapshot.definition.name ?? item.graphId} · ${item.nodeName || item.nodeId}`;
          const key = `${item.sessionId}:${item.kind}:${item.requestId}`;
          return item.kind === 'permission' && item.permission
            ? <PermissionCard key={key} permission={{ ...item.permission, id: item.requestId }} sessionId={item.sessionId} projectName={projectName} origin={origin} onResolved={refreshGraph} />
            : item.kind === 'question' && item.question
              ? <QuestionCard key={key} question={{ ...item.question, id: item.requestId }} sessionId={item.sessionId} origin={origin} onResolved={refreshGraph} /> : null;
        })}
      </div>}
      <PendingSubmission items={submissions} onRestore={onRestoreSubmission} onRetry={onRetrySubmission} />
      <GraphRequestPages session={session} projectName={projectName} onResolved={refreshGraph} />
      <DelegationRequests session={session} projectName={projectName} onSnapshot={onSnapshot} />
      <MessageQueue session={session} disabled={pending} onSnapshot={onSnapshot} onInterrupt={onInterrupt} />
      {general && generalControls}
      {harnessUnavailable && <p role="status" className="form-error">The selected harness is not installed.</p>}
      {graphProgress}
      <MessageComposer session={session} onSnapshot={onSnapshot} steeringOnly={session.automation?.status === 'running'} projectId={general ? undefined : session.projectId} placeholder={`Message ${title}`} draft={draft} onDraftChange={onDraftChange} onSend={onSend} onStop={onStop} running={running} disabled={pending || harnessUnavailable}
        onTranscription={onTranscription}
        graphControl={IS_MOBILE_HOST ? undefined : graphControl}
        modelControl={<ModelPicker key={`${session.id}/${session.harness}`} session={session} disabled={pending || running} optionsDisabled={pending || disconnected} onSave={onModel} onSnapshot={onSnapshot} graphControl={IS_MOBILE_HOST ? graphControl : undefined} />} />
      <SessionStatusBar session={session} />
      {catalogError && <div className="form-error" role="alert">{catalogError}<Button size="sm" variant="ghost" onClick={() => void reload().catch(() => {})}>Retry</Button></div>}
    </div>
    </div>
    {activeSubagentId && <>
      <div className="focus-subagent-navigation">
        <Button variant="ghost" size="sm" onClick={onBackToSession} title={`Back to ${title}`}><ArrowLeft /><span>Back to {title}</span></Button>
        <span title={activeSubagent?.title}>{activeSubagent?.title || 'Subagent'}</span>
      </div>
      <SubagentView key={activeSubagentId} session={activeSubagent} onSnapshot={onSnapshot} onHistory={onHistory} />
    </>}
  </SessionNavigationProvider>;
}
