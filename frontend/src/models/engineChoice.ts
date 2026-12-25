import { api, engine, studioConnected } from '../api'

export function localOwner() {
  const state = engine.value
  return (
    !!state &&
    state.phase === 'running' &&
    !state.config.remote &&
    !state.ownerLocked &&
    !state.studioLogin &&
    !state.studioStopping &&
    (!state.pid || !!state.managedLogin)
  )
}

export function nativeInference() {
  return localOwner() && !(studioConnected() && engine.value?.config.studioInference)
}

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
