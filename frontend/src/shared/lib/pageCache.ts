// Last-seen results of page queries, so a page the user returns to can show
// what it showed before while it refetches. Lives in memory only: nothing is
// written to browser storage, and it is cleared when the session ends.
const MAX_ENTRIES = 50

const entries = new Map<string, unknown>()

export function readPageCache<T>(key: string): T | undefined {
  return entries.get(key) as T | undefined
}

export function writePageCache(key: string, value: unknown): void {
  entries.delete(key)
  entries.set(key, value)
  if (entries.size > MAX_ENTRIES) {
    const oldest = entries.keys().next().value
    if (oldest !== undefined) {
      entries.delete(oldest)
    }
  }
}

export function dropPageCache(key: string): void {
  entries.delete(key)
}

export function clearPageCache(): void {
  entries.clear()
}
