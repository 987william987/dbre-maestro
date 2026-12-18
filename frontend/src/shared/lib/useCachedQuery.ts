import { useCallback, useEffect, useRef, useState } from 'react'
import { dropPageCache, readPageCache, writePageCache } from '@/shared/lib/pageCache'

type CachedQueryState<T> = {
  data: T | undefined
  loaded: boolean
  stale: boolean
  error: unknown
}

export type CachedQuery<T> = CachedQueryState<T> & {
  /** Refetch the current query, keeping what is on screen meanwhile. */
  reload: () => Promise<void>
  /** Patch the data in place after a local change, without a refetch. */
  setData: (updater: (current: T) => T) => void
}

// Fade for rows that may be out of date. The delay keeps a quick background
// refetch invisible; only a slow one dims the rows.
export const STALE_ROWS_CLASS = 'opacity-60 transition-opacity delay-300 duration-200'

/**
 * Loads a page query and remembers its last result under `cacheKey`.
 *
 * - `data` starts from the remembered result when there is one, so a page the
 *   user returns to shows its previous content at once while it refetches.
 * - `loaded` is false only while there is nothing at all to show (skeleton).
 * - `stale` is true while a refetch is in flight or after it failed.
 * - When `cacheKey` changes (filters, paging) the previous rows stay until
 *   the new result arrives; only the latest request's result is applied.
 */
export function useCachedQuery<T>(cacheKey: string, fetcher: () => Promise<T>): CachedQuery<T> {
  const [state, setState] = useState<CachedQueryState<T>>(() => {
    const cached = readPageCache<T>(cacheKey)
    return { data: cached, loaded: cached !== undefined, stale: true, error: null }
  })
  const fetcherRef = useRef(fetcher)
  const cacheKeyRef = useRef(cacheKey)
  const requestSeqRef = useRef(0)

  useEffect(() => {
    fetcherRef.current = fetcher
    cacheKeyRef.current = cacheKey
  })

  const run = useCallback(async (key: string) => {
    const requestSeq = ++requestSeqRef.current
    const cached = readPageCache<T>(key)
    setState((current) => ({
      data: cached !== undefined ? cached : current.data,
      loaded: current.loaded || cached !== undefined,
      stale: true,
      error: null,
    }))

    try {
      const data = await fetcherRef.current()
      writePageCache(key, data)
      if (requestSeq === requestSeqRef.current) {
        setState({ data, loaded: true, stale: false, error: null })
      }
    } catch (error) {
      // A failed refetch means the remembered result can no longer be trusted.
      dropPageCache(key)
      if (requestSeq === requestSeqRef.current) {
        setState((current) => ({ ...current, loaded: true, error }))
      }
    }
  }, [])

  useEffect(() => {
    void run(cacheKey)
    return () => {
      // Ignore whatever is still in flight for the previous key or after unmount.
      requestSeqRef.current += 1
    }
  }, [cacheKey, run])

  const reload = useCallback(() => run(cacheKeyRef.current), [run])

  const setData = useCallback((updater: (current: T) => T) => {
    const cached = readPageCache<T>(cacheKeyRef.current)
    if (cached !== undefined) {
      writePageCache(cacheKeyRef.current, updater(cached))
    }
    setState((current) => (current.data === undefined ? current : { ...current, data: updater(current.data) }))
  }, [])

  return { ...state, reload, setData }
}
