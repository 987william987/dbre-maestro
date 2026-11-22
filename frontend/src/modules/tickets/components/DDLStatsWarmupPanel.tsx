import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { ApiError } from '@/shared/api/client'
import { warmUpTicketDDLStats } from '@/modules/tickets/api'
import type { DDLStatsWarmupResult } from '@/shared/types/ticket'

type Props = {
  ticketNo: string
  // Limits the warm-up to one statement; omitted means every pending statement of the ticket.
  executionID?: number
}

// Lets the executor warm table statistics before an ADD/DROP COLUMN and see how long the DDL is expected
// to block the table; pressing it again usually shows a shorter estimate as more pages are cached.
export function DDLStatsWarmupPanel({ ticketNo, executionID }: Props) {
  const { t } = useTranslation()
  const [state, setState] = useState<{ loading: boolean; result: DDLStatsWarmupResult | null; error: string }>({ loading: false, result: null, error: '' })

  async function run() {
    setState((current) => ({ ...current, loading: true, error: '' }))
    try {
      const result = await warmUpTicketDDLStats(ticketNo, executionID)
      setState({ loading: false, result, error: '' })
    } catch (requestError) {
      setState({ loading: false, result: null, error: requestError instanceof ApiError ? requestError.message : t('tickets.ddlStatsWarmup.requestFailed') })
    }
  }

  return (
    <section className="space-y-2 rounded-lg border border-border bg-panel-soft px-3 py-2 text-[12px] text-ink">
      <div className="flex items-center justify-between gap-3">
        <p className="font-semibold">{t('tickets.ddlStatsWarmup.title')}</p>
        <button
          type="button"
          onClick={() => void run()}
          disabled={state.loading}
          className="inline-flex h-8 shrink-0 items-center rounded-lg border border-border px-3 font-semibold transition hover:border-accent hover:text-accent disabled:opacity-60"
        >
          {state.loading ? t('tickets.ddlStatsWarmup.running') : t('tickets.ddlStatsWarmup.run')}
        </button>
      </div>
      <p className="text-muted">{t('tickets.ddlStatsWarmup.hint')}</p>
      {state.error ? <p className="break-words text-rose-700 dark:text-rose-300">{state.error}</p> : null}
      {state.result && state.result.tables.length === 0 ? <p className="text-muted">{t('tickets.ddlStatsWarmup.noTarget')}</p> : null}
      {state.result && state.result.tables.length > 0 ? (
        <ul className="space-y-1">
          {state.result.tables.map((table) => (
            <li key={`${table.database}.${table.table}`} className="font-mono">
              <p>
                {t('tickets.ddlStatsWarmup.line', {
                  table: `${table.database}.${table.table}`,
                  seconds: (table.estimated_block_ms / 1000).toFixed(2),
                  rounds: table.rounds_ms.map((ms) => `${(ms / 1000).toFixed(2)}s`).join(' → '),
                })}
                {' · '}
                {t(`tickets.ddlStatsWarmup.stop.${table.stop_reason}`)}
              </p>
              {table.error ? <p className="break-words text-rose-700 dark:text-rose-300">{table.error}</p> : null}
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  )
}
