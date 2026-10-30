import { useTranslation } from 'react-i18next'
import type { DDLPrecheckResult } from '@/shared/types/ticket'

type Props = {
  loading: boolean
  result: DDLPrecheckResult | null
  // Message of a precheck request that failed outright; shown as "could not check", execution stays allowed.
  requestError: string
}

export function DDLPrecheckSummary({ loading, result, requestError }: Props) {
  const { t } = useTranslation()
  if (loading) {
    return <p className="text-[12px] text-muted">{t('tickets.ddlPrecheck.loading')}</p>
  }
  if (requestError) {
    return (
      <div className="space-y-1 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-[12px] text-amber-800 dark:border-amber-900 dark:bg-amber-950/40 dark:text-amber-200">
        <p className="font-semibold">{t('tickets.ddlPrecheck.requestFailed')}</p>
        <p className="break-words">{requestError}</p>
        <p>{t('tickets.ddlPrecheck.proceedHint')}</p>
      </div>
    )
  }
  if (!result) {
    return null
  }
  if (result.status === 'clear') {
    return (
      <p className="rounded-lg border border-emerald-200 bg-emerald-50 px-3 py-2 text-[12px] text-emerald-800 dark:border-emerald-900 dark:bg-emerald-950/40 dark:text-emerald-200">
        {t('tickets.ddlPrecheck.clear', { seconds: result.long_transaction_threshold_seconds })}
      </p>
    )
  }
  return (
    <div className="max-h-[50vh] space-y-3 overflow-y-auto text-[12px]">
      {result.lock_holders.length > 0 ? (
        <section className="space-y-1">
          <p className="font-semibold text-rose-700 dark:text-rose-300">{t('tickets.ddlPrecheck.lockHoldersTitle', { count: result.lock_holders.length })}</p>
          <ul className="space-y-1">
            {result.lock_holders.map((holder) => (
              <li key={`${holder.thread_id}-${holder.database}-${holder.table}-${holder.lock_type}`} className="rounded-md border border-border bg-panel-soft px-2 py-1.5 text-ink">
                <p className="font-mono">
                  {t('tickets.ddlPrecheck.lockHolderLine', {
                    thread: holder.thread_id,
                    account: `${holder.user}@${holder.host}`,
                    table: `${holder.database}.${holder.table}`,
                    lock: `${holder.lock_type} ${holder.lock_status}`,
                    command: holder.command,
                    seconds: holder.time_seconds,
                  })}
                </p>
                {holder.info ? <p className="break-words font-mono text-muted">{holder.info}</p> : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {result.long_transactions.length > 0 ? (
        <section className="space-y-1">
          <p className="font-semibold text-amber-700 dark:text-amber-300">
            {t('tickets.ddlPrecheck.longTransactionsTitle', { count: result.long_transactions.length, seconds: result.long_transaction_threshold_seconds })}
          </p>
          <ul className="space-y-1">
            {result.long_transactions.map((trx) => (
              <li key={trx.thread_id} className="rounded-md border border-border bg-panel-soft px-2 py-1.5 text-ink">
                <p className="font-mono">
                  {t('tickets.ddlPrecheck.longTransactionLine', {
                    thread: trx.thread_id,
                    account: `${trx.user}@${trx.host}`,
                    age: trx.age_seconds,
                    state: trx.state,
                    command: trx.command,
                  })}
                </p>
                {trx.info ? <p className="break-words font-mono text-muted">{trx.info}</p> : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {result.unavailable.length > 0 ? (
        <section className="space-y-1">
          <p className="font-semibold text-amber-700 dark:text-amber-300">{t('tickets.ddlPrecheck.unavailableTitle')}</p>
          <ul className="space-y-1">
            {result.unavailable.map((item) => (
              <li key={`${item.check}-${item.reason}`} className="rounded-md border border-border bg-panel-soft px-2 py-1.5 text-ink">
                <p>
                  <span className="font-semibold">{t(`tickets.ddlPrecheck.checks.${item.check}`)}</span>
                  {'：'}
                  {t(`tickets.ddlPrecheck.reasons.${item.reason}`, { defaultValue: item.reason })}
                </p>
                {item.detail ? <p className="break-words font-mono text-muted">{item.detail}</p> : null}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      <p className="text-muted">{t('tickets.ddlPrecheck.proceedHint')}</p>
    </div>
  )
}
