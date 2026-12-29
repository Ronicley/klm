import { EngineRequestError } from '../../engine';

// Retry the whole read once. A stale project cursor must restart at page one.
export async function retryRead<T>(read: () => Promise<T>, signal?: AbortSignal): Promise<T> {
  try { return await read(); }
  catch (error) {
    if (signal?.aborted || !(error instanceof EngineRequestError) || ![409, 502, 503, 504].includes(error.status)) throw error;
    await new Promise(resolve => setTimeout(resolve, 300));
    signal?.throwIfAborted();
    return read();
  }
}
