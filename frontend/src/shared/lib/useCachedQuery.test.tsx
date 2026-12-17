import { act, renderHook, waitFor } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { readPageCache, writePageCache } from './pageCache'
import { useCachedQuery } from './useCachedQuery'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

// List pages rely on this hook to feel instant: show what was there before,
// refetch quietly, and never let the table collapse back into a skeleton.
describe('useCachedQuery', () => {
  it('有上次的結果時立即提供，並仍然重抓換成最新的', async () => {
    writePageCache('list', ['old'])
    const refetch = deferred<string[]>()
    const { result } = renderHook(() => useCachedQuery('list', () => refetch.promise))

    expect(result.current.data).toEqual(['old'])
    expect(result.current.loaded).toBe(true)
    expect(result.current.stale).toBe(true)

    await act(async () => {
      refetch.resolve(['new'])
    })
    expect(result.current.data).toEqual(['new'])
    expect(result.current.stale).toBe(false)
    expect(readPageCache('list')).toEqual(['new'])
  })

  it('沒有上次的結果時 loaded 為 false，資料回來後才變 true', async () => {
    const { result } = renderHook(() => useCachedQuery('list', async () => ['first']))
    expect(result.current.loaded).toBe(false)
    await waitFor(() => expect(result.current.loaded).toBe(true))
    expect(result.current.data).toEqual(['first'])
  })

  // Changing a filter must not blank the table, and a slow answer to the old
  // filter must not overwrite the answer to the new one.
  it('查詢條件改變時保留原資料，且只採用最後一次請求的結果', async () => {
    const first = deferred<string[]>()
    const second = deferred<string[]>()
    const fetcher = vi.fn<(key: string) => Promise<string[]>>((key) => (key === 'a' ? first.promise : second.promise))
    const { result, rerender } = renderHook(({ cacheKey }) => useCachedQuery(cacheKey, () => fetcher(cacheKey)), { initialProps: { cacheKey: 'a' } })

    rerender({ cacheKey: 'b' })
    await act(async () => {
      second.resolve(['from b'])
    })
    expect(result.current.data).toEqual(['from b'])

    rerender({ cacheKey: 'b' })
    await act(async () => {
      first.resolve(['late answer for a'])
    })
    expect(result.current.data).toEqual(['from b'])
    expect(result.current.loaded).toBe(true)
  })

  it('重抓失敗時回報錯誤、保留畫面上的資料，並丟棄暫存', async () => {
    writePageCache('list', ['old'])
    const failure = new Error('forbidden')
    const { result } = renderHook(() => useCachedQuery<string[]>('list', async () => { throw failure }))

    await waitFor(() => expect(result.current.error).toBe(failure))
    expect(result.current.data).toEqual(['old'])
    expect(result.current.stale).toBe(true)
    expect(readPageCache('list')).toBeUndefined()
  })

  it('setData 就地修改畫面資料與暫存，reload 會重新向伺服器要', async () => {
    const fetcher = vi.fn(async () => ['server'])
    const { result } = renderHook(() => useCachedQuery('list', fetcher))
    await waitFor(() => expect(result.current.loaded).toBe(true))

    act(() => {
      result.current.setData((current) => [...current, 'local'])
    })
    expect(result.current.data).toEqual(['server', 'local'])
    expect(readPageCache('list')).toEqual(['server', 'local'])

    await act(async () => {
      await result.current.reload()
    })
    expect(fetcher).toHaveBeenCalledTimes(2)
    expect(result.current.data).toEqual(['server'])
  })
})
