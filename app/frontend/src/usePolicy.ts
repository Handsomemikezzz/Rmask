import { useCallback, useEffect, useRef, useState } from 'react'
import { api, Policy } from './api'

const norm = (p: Policy): Policy => ({ ...p, kinds: p.kinds ?? {}, terms: p.terms ?? [], allow: p.allow ?? [], rules: p.rules ?? [] })

/**
 * The detection policy as the Settings page edits it. Every change shows at
 * once and is sent in the background; the reply from the backend (which
 * normalises it) replaces what is shown. Requests go one at a time, and edits
 * made while one is in flight are sent together afterwards, so a slow reply
 * can't overwrite a newer edit. A failed request rolls the page back to the
 * last state the backend accepted.
 *
 * `version` goes up whenever the backend's policy is known to have changed;
 * the preview reruns on it.
 */
export function usePolicy(onError: (e: unknown) => void) {
  const [policy, setPolicy] = useState<Policy | null>(null)
  const [version, setVersion] = useState(0)
  const desired = useRef<Policy | null>(null) // what the page shows
  const server = useRef<Policy | null>(null) // what the backend last accepted
  const inflight = useRef(false)
  const dirty = useRef(false)
  const waiters = useRef<((ok: boolean) => void)[]>([])
  const alive = useRef(true)
  const fail = useRef(onError)
  fail.current = onError

  const adopt = useCallback((p: Policy) => {
    const n = norm(p)
    server.current = n
    desired.current = n
    dirty.current = false
    setPolicy(n)
    setVersion((v) => v + 1)
  }, [])

  useEffect(() => {
    alive.current = true
    api.GetPolicy().then((p) => { if (alive.current) adopt(p) }).catch(() => {})
    return () => { alive.current = false }
  }, [adopt])

  const flush = useCallback(async () => {
    if (inflight.current) return
    inflight.current = true
    while (dirty.current && alive.current) {
      dirty.current = false
      const sent = desired.current as Policy
      const mine = waiters.current
      waiters.current = []
      try {
        const res = norm(await api.SetPolicy(sent))
        if (!alive.current) break
        server.current = res
        if (!dirty.current) { desired.current = res; setPolicy(res) }
        setVersion((v) => v + 1)
        mine.forEach((w) => w(true))
      } catch (e) {
        if (!alive.current) break
        fail.current(e)
        dirty.current = false
        desired.current = server.current
        setPolicy(server.current)
        setVersion((v) => v + 1)
        const later = waiters.current
        waiters.current = []
        mine.concat(later).forEach((w) => w(false))
      }
    }
    inflight.current = false
  }, [])

  /** Change the policy. Resolves true when the backend accepted it. */
  const update = useCallback((mut: (p: Policy) => Policy): Promise<boolean> => {
    if (!desired.current) return Promise.resolve(false)
    desired.current = mut(desired.current)
    setPolicy(desired.current)
    dirty.current = true
    return new Promise<boolean>((resolve) => {
      waiters.current.push(resolve)
      void flush()
    })
  }, [flush])

  /** Back to the defaults; throws when the backend refuses. */
  const reset = useCallback(async () => { adopt(await api.ResetPolicy()) }, [adopt])

  return { policy, version, update, reset }
}
