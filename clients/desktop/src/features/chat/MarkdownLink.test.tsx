import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { ChatMessage } from './ChatMessage';
import { FileLinkContext, linkedFilePath, MarkdownLink } from './MarkdownLink';

const { request, invoke } = vi.hoisted(() => ({ request: vi.fn(), invoke: vi.fn() }));
vi.mock('../../engine', () => ({ request }));
vi.mock('@tauri-apps/api/core', () => ({ invoke }));
vi.mock('../../platform', () => ({ IS_DESKTOP: true, resolveEngineURL: () => 'http://localhost:7331' }));
vi.mock('../graphs/PlanReader', () => ({ PlanReader: ({ title, text, onClose, initialMode }: { title: string; text: string; onClose: () => void; initialMode: string }) => <span role="dialog" aria-label={title}><span>{initialMode}</span><span>{text}</span><button onClick={onClose}>Close reader</button></span> }));
afterEach(() => { cleanup(); vi.resetAllMocks(); });

it('opens a Windows plan link from rendered assistant Markdown with its message identity', async () => {
  const path = 'C:/Users/test/AppData/Local/Temp/opencode/plan-166.md';
  request.mockResolvedValue({ text: '# Plan' });
  render(<FileLinkContext.Provider value={{ sessionId: 'session-1', path: '' }}><ChatMessage message={{ id: 'reply', role: 'assistant', text: `[Plan](${path}) [Blocked](javascript:alert)` }} /></FileLinkContext.Provider>);
  fireEvent.click(screen.getByRole('link', { name: 'Plan' }));
  expect(request).toHaveBeenCalledWith(`/api/sessions/session-1/file?path=${encodeURIComponent(path)}&eventId=reply`, 'GET', undefined, 15000, expect.any(AbortSignal));
  expect((await screen.findByRole('dialog')).textContent).toContain('reading');
  expect(screen.queryByRole('link', { name: 'Blocked' })).toBeNull();
  expect(invoke).not.toHaveBeenCalled();
});

it('recognizes local file links without claiming external URLs or anchors', () => {
  expect(linkedFilePath('http://tauri.localhost/docs/operacoes/plano.md')).toBe('docs/operacoes/plano.md');
  expect(linkedFilePath('/docs/plan%20one.md')).toBe('docs/plan one.md');
  expect(linkedFilePath('../next.md', 'docs/plans/first.md')).toBe('docs/next.md');
  for (const href of ['#section', 'https://example.com/plan.md', 'https://tauri.localhost.evil/plan.md', '/api/state', 'mailto:user@example.com', '/docs/%zz.md']) {
    expect(linkedFilePath(href)).toBeNull();
  }
});

it('reads the clicked file from the owning conversation and closes the internal reader', async () => {
  request.mockResolvedValue({ text: '# Deployment plan' });
  render(<FileLinkContext.Provider value={{ sessionId: 'session-1', path: '' }}><MarkdownLink href="http://tauri.localhost/docs/plan.md">Plan</MarkdownLink></FileLinkContext.Provider>);
  fireEvent.click(screen.getByRole('link', { name: 'Plan' }));
  expect(request).toHaveBeenCalledWith('/api/sessions/session-1/file?path=docs%2Fplan.md', 'GET', undefined, 15000, expect.any(AbortSignal));
  expect((await screen.findByRole('dialog')).textContent).toContain('# Deployment plan');
  expect(invoke).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole('button', { name: 'Close reader' }));
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('keeps read errors in the chat and allows retrying the link', async () => {
  request.mockRejectedValueOnce(new Error('File not found.')).mockResolvedValueOnce({ text: 'hello' });
  render(<FileLinkContext.Provider value={{ sessionId: 'session-1', path: '' }}><MarkdownLink href="notes.txt">Notes</MarkdownLink></FileLinkContext.Provider>);
  fireEvent.click(screen.getByRole('link'));
  expect((await screen.findByRole('alert')).textContent).toContain('File not found.');
  expect(screen.queryByRole('dialog')).toBeNull();
  fireEvent.click(screen.getByRole('link'));
  expect((await screen.findByRole('dialog')).textContent).toContain('plain');
});
