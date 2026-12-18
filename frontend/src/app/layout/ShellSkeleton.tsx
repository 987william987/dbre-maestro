import { LoadingBlock } from '@/shared/ui/LoadingBlock'

export const SIDEBAR_COLLAPSED_STORAGE_KEY = 'dbre-maestro.sidebarCollapsed'

export function readSidebarCollapsed(): boolean {
  try {
    return window.localStorage.getItem(SIDEBAR_COLLAPSED_STORAGE_KEY) === 'true'
  } catch {
    return false
  }
}

const NAV_PLACEHOLDER_COUNT = 8

// Outline of AppShell shown while the session is being verified. It mirrors
// the shell's frame (sidebar width, header rows, page padding) so the real
// shell replaces it without anything moving.
export function ShellSkeleton() {
  const collapsed = readSidebarCollapsed()
  return (
    <div className="flex h-screen text-ink">
      <aside aria-hidden="true" className={`hidden shrink-0 flex-col gap-2 border-r border-border bg-panel px-3 pt-20 dark:bg-sidebar lg:flex ${collapsed ? 'w-[72px]' : 'w-64'}`}>
        {Array.from({ length: NAV_PLACEHOLDER_COUNT }, (_, index) => (
          <span key={index} className="h-10 animate-pulse rounded-xl bg-panel-soft motion-reduce:animate-none" />
        ))}
      </aside>
      <div className="flex min-w-0 flex-1 flex-col">
        <div aria-hidden="true" className="shrink-0 border-b border-border bg-panel">
          <div className="flex h-16 items-center gap-3 border-b border-border px-4 sm:px-6">
            <span className="h-8 w-8 animate-pulse rounded-lg bg-panel-soft motion-reduce:animate-none" />
            <span className="h-3 w-40 animate-pulse rounded bg-panel-soft motion-reduce:animate-none" />
          </div>
          {/* Breadcrumb row: only exists on large screens in the real shell. */}
          <div className="hidden h-14 items-center px-4 sm:px-6 lg:flex">
            <span className="h-3 w-56 animate-pulse rounded bg-panel-soft motion-reduce:animate-none" />
          </div>
        </div>
        <main className="relative min-h-0 flex-1 overflow-y-auto bg-page">
          <div className="p-3 sm:p-4">
            <LoadingBlock className="min-h-[320px] rounded-xl" />
          </div>
        </main>
      </div>
    </div>
  )
}
