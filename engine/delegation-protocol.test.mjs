import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const metadata = { name: 'subagent_run', specDigest: 'fixture-digest' };
const source = readFileSync(new URL('./delegation-protocol.mjs', import.meta.url), 'utf8')
  .replace('/*KLM_DELEGATION_METADATA*/{}', JSON.stringify(metadata));
const { createDelegationTransport } = await import(`data:text/javascript;base64,${Buffer.from(source).toString('base64')}`);
const originalFetch = globalThis.fetch;
const request = { operationId: 'operation', children: [{ key: 'child', task: 'Fixture task' }] };

try {
  for (const loggingFails of [false, true]) {
    const calls = [];
    globalThis.fetch = async (_url, options) => {
      const call = JSON.parse(options.body);
      calls.push(call);
      if (call.method === 'klm/delegation/wait') throw new DOMException('Original polling timeout', 'TimeoutError');
      if (call.method === 'klm/delegation/failure') {
        assert.equal(options.signal.aborted, false, 'diagnostics must outlive the fatal signal');
        assert.deepEqual(call.params, { batchId: 'batch', nativeCallId: 'native-call', phase: 'klm/delegation/wait', name: 'TimeoutError', message: 'Original polling timeout' });
        if (loggingFails) throw new TypeError('Diagnostic endpoint unavailable');
      }
      const result = call.method === 'klm/delegation/ready'
        ? { version: 1, specDigest: metadata.specDigest, maxChildren: 8, maxConcurrency: 4, activeBatchLimit: 1 }
        : call.method === 'klm/delegation/admit'
          ? { version: 1, accepted: true, batchId: 'batch', operationId: 'operation', childCount: 1, maxConcurrency: 4 }
          : { recorded: true, cancelled: true };
      return new Response(JSON.stringify({ result }));
    };
    const transport = createDelegationTransport({ parentRole: '', bridgeUrl: 'http://127.0.0.1:1234/mcp', bridgeToken: 'fixture-secret' });
    await assert.rejects(transport.execute(request, 'native-call', new AbortController().signal), /Original polling timeout/);
    assert.deepEqual(calls.map(call => call.method), ['klm/delegation/ready', 'klm/delegation/admit', 'klm/delegation/wait', 'klm/delegation/failure', 'klm/delegation/cancel']);
    assert.equal(transport.canContinue(), false);
    assert.throws(() => transport.assertCanContinue(), /Original polling timeout/);
    await assert.rejects(transport.gate('read'), /Original polling timeout/);
    assert.equal(calls.length, 5, 'fatal cleanup must not repeat diagnostics or admission');
  }
} finally { globalThis.fetch = originalFetch; }

console.log('Delegation diagnostics preserve the original failure before cancellation.');
