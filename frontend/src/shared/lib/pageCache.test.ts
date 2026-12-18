import { beforeEach, describe, expect, it } from 'vitest'
import { clearPageCache, dropPageCache, readPageCache, writePageCache } from './pageCache'

describe('pageCache', () => {
  beforeEach(() => {
    clearPageCache()
  })

  it('記住最後一次寫入的結果，並可單筆移除', () => {
    writePageCache('a', { total: 1 })
    writePageCache('a', { total: 2 })
    expect(readPageCache('a')).toEqual({ total: 2 })
    dropPageCache('a')
    expect(readPageCache('a')).toBeUndefined()
  })

  // The cache holds whatever queries a long-lived tab has run; without a cap
  // it grows for as long as the tab stays open.
  it('超過上限時淘汰最久沒寫入的，不會無限長大', () => {
    for (let index = 0; index < 51; index += 1) {
      writePageCache(`key-${index}`, index)
    }
    expect(readPageCache('key-0')).toBeUndefined()
    expect(readPageCache('key-1')).toBe(1)
    expect(readPageCache('key-50')).toBe(50)
  })
})
