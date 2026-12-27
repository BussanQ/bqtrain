import { api,nativeOwner } from '../api'
export const localOwner=nativeOwner
export const nativeInference=nativeOwner

export interface EngineChoice {
  engine: string
  engine_reason?: string
}

export function resolveEngine(body: object, signal?: AbortSignal) {
  return api<EngineChoice>('/api/inference/engine-route', body, 'POST', undefined, signal)
}

// The two KeepAlive pages mount only their visible manager. A page opened
// while a save is pending must read after that save, even on slow disks.
const writes = new Set<Promise<unknown>>()
export async function trackEngineWrite<T>(request: Promise<T>) {
  writes.add(request)
  try {
    return await request
  } finally {
    writes.delete(request)
  }
}
export function pendingEngineWrites() {
  return Promise.allSettled([...writes])
}
