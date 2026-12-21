import { fireEvent, render, screen } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import type { GraphRunProjection } from '../../engine';
import { GraphRunControl } from './GraphRunControl';

const run: GraphRunProjection = {
  id: 'run', graphId: 'graph', active: true, status: 'running', revision: '1',
  snapshot: { id: 'graph', revision: '1', layout: { positions: {} }, definition: { name: 'Graph', description: '', enabled: true, initial_node: 'agent', nodes: { agent: { type: 'agent', agent: 'worker' } }, choices: {} } },
  activeNodeIds: ['agent'], completedNodeIds: [], completedChoiceIds: [], collectingJoinIds: [],
};

describe('GraphRunControl', () => {
  it.each(['starting', 'running', 'pausing', 'paused'] as const)('can stop a %s graph independently of pause/resume', status => {
    const onControl = vi.fn();
    render(<GraphRunControl run={{ ...run, status }} pending={false} error="" onControl={onControl} />);
    fireEvent.click(screen.getByRole('button', { name: 'Stop graph' }));
    expect(onControl).toHaveBeenCalledExactlyOnceWith('stop');
    fireEvent.click(screen.getByRole('button', { name: status === 'paused' || status === 'pausing' ? 'Resume' : 'Pause' }));
    expect(onControl).toHaveBeenLastCalledWith(status === 'paused' || status === 'pausing' ? 'resume' : 'pause');
  });

  it('blocks repeated controls during requests and shutdown, and shows failures', () => {
    const onControl = vi.fn();
    const { rerender } = render(<GraphRunControl run={run} pending error="" onControl={onControl} />);
    expect(screen.getByRole('button', { name: 'Stop graph' })).toBeDisabled();
    rerender(<GraphRunControl run={{ ...run, status: 'ending' }} pending={false} error="" onControl={onControl} />);
    expect(screen.getByRole('button', { name: 'Stop graph' })).toBeDisabled();
    expect(screen.getByRole('button', { name: 'Pause' })).toBeDisabled();
    rerender(<GraphRunControl run={run} pending={false} error="Could not stop graph." onControl={onControl} />);
    expect(screen.getByRole('alert')).toHaveTextContent('Could not stop graph.');
    expect(screen.getByRole('button', { name: 'Stop graph' })).toBeEnabled();
    expect(onControl).not.toHaveBeenCalled();
  });
});
