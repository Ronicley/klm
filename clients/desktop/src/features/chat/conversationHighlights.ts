// Ranges leave React's Markdown tree, clipboard content and native selection intact.
export function conversationRanges(root: HTMLElement, query: string) {
  const pattern = new RegExp(query.replace(/[.*+?^${}()|[\]\\]/g, '\\$&'), 'giu');
  const messages = new Map<string, Range[]>();
  for (const body of root.querySelectorAll<HTMLElement>('[data-message-id] .message-text')) {
    if (body.closest('.consultation-activity')) continue;
    const id = body.closest<HTMLElement>('[data-message-id]')!.dataset.messageId!;
    const ranges: Range[] = [];
    messages.set(id, ranges);
    const nodes: { node: Text; start: number }[] = [];
    const walker = document.createTreeWalker(body, NodeFilter.SHOW_TEXT);
    let text = '';
    for (let node = walker.nextNode() as Text | null; node; node = walker.nextNode() as Text | null) {
      if (node.parentElement?.closest('.mention-badge, button, .flowchart-error')) {
        text += '\0';
        continue;
      }
      if (!node.length) continue;
      nodes.push({ node, start: text.length });
      text += node.data;
    }
    let cursor = 0;
    for (const match of text.matchAll(pattern)) {
      const end = match.index + match[0].length;
      while (cursor + 1 < nodes.length && nodes[cursor + 1].start <= match.index) cursor++;
      const range = document.createRange();
      range.setStart(nodes[cursor].node, match.index - nodes[cursor].start);
      while (cursor + 1 < nodes.length && nodes[cursor + 1].start < end) cursor++;
      range.setEnd(nodes[cursor].node, end - nodes[cursor].start);
      ranges.push(range);
    }
  }
  return messages;
}

export function paintMatches(messages: Map<string, Range[]>, current?: Range) {
  if (typeof Highlight === 'undefined' || !CSS.highlights) return;
  // Registry is document-wide. Each viewer removes only its own ranges.
  const all = CSS.highlights.get('chat-match') ?? new Highlight();
  const active = CSS.highlights.get('chat-match-active') ?? new Highlight();
  active.priority = 1;
  for (const ranges of messages.values()) for (const range of ranges) all.add(range);
  CSS.highlights.set('chat-match', all);
  if (current) active.add(current);
  CSS.highlights.set('chat-match-active', active);
  return () => {
    for (const ranges of messages.values()) for (const range of ranges) all.delete(range);
    if (current) active.delete(current);
  };
}

export function revealMatch(root: HTMLElement, range: Range) {
  const rect = range.getClientRects?.()[0];
  if (!rect) return;
  const block = range.startContainer.parentElement?.closest<HTMLElement>('pre, .markdown-table');
  if (block) {
    const box = block.getBoundingClientRect();
    if (rect.left < box.left || rect.right > box.right) block.scrollLeft += rect.left - box.left - block.clientWidth / 3;
  }
  root.scrollTop += rect.top - root.getBoundingClientRect().top + (rect.height - root.clientHeight) / 2;
}
