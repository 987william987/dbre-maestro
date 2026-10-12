import { useTranslation } from 'react-i18next'

const MASK_MODE_EXAMPLES = {
  full: '{}',
  partial: '{\n  "keep_prefix": 3,\n  "keep_suffix": 4,\n  "mask_char": "*"\n}',
  hash: '{}',
  email: '{\n  "keep_local_prefix": 1,\n  "keep_domain": true,\n  "replacement": "****"\n}',
  fixed: '{\n  "value": "[REDACTED]"\n}',
  numeric: '{\n  "operation": "round",\n  "decimals": 0\n}',
  datetime: '{\n  "granularity": "day"\n}',
  ip: '{\n  "keep_segments": 2\n}',
} as const

const MODE_GUIDES = [
  {
    mode: 'full',
    noteCount: 2,
  },
  {
    mode: 'partial',
    noteCount: 3,
  },
  {
    mode: 'hash',
    noteCount: 2,
  },
  {
    mode: 'email',
    noteCount: 1,
  },
  {
    mode: 'fixed',
    noteCount: 2,
  },
  {
    mode: 'numeric',
    noteCount: 2,
  },
  {
    mode: 'datetime',
    noteCount: 1,
  },
  {
    mode: 'ip',
    noteCount: 1,
  },
] as const

const RULE_EXAMPLES = [
  {
    titleKey: 'phone',
    pattern: '^(mobile|phone)$',
    matchType: 'regex',
    maskMode: 'partial',
    config: '{\n  "keep_prefix": 3,\n  "keep_suffix": 4,\n  "mask_char": "*"\n}',
  },
  {
    titleKey: 'email',
    pattern: '^email$',
    matchType: 'regex',
    maskMode: 'email',
    config: '{\n  "keep_local_prefix": 1,\n  "keep_domain": true,\n  "replacement": "****"\n}',
  },
  {
    titleKey: 'wallet',
    pattern: '^(wallet_address|from_addr|to_addr)$',
    matchType: 'regex',
    maskMode: 'partial',
    config: '{\n  "keep_prefix": 4,\n  "keep_suffix": 4,\n  "mask_text": "......"\n}',
  },
  {
    titleKey: 'secret',
    pattern: '^(private_key|mnemonic|salt)$',
    matchType: 'regex',
    maskMode: 'fixed',
    config: '{\n  "value": "[REDACTED]"\n}',
  },
  {
    titleKey: 'datetime',
    pattern: '^(created_at|tx_time)$',
    matchType: 'regex',
    maskMode: 'datetime',
    config: '{\n  "granularity": "day"\n}',
  },
  {
    titleKey: 'ip',
    pattern: '^(ip_address|login_ip)$',
    matchType: 'regex',
    maskMode: 'ip',
    config: '{\n  "keep_segments": 2\n}',
  },
] as const

export function MaskingDSLGuidePage() {
  const { t } = useTranslation()

  return (
    <div className="flex min-h-full flex-col gap-3 p-3 sm:p-4">
      <section className="rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4 py-3">
          <p className="text-[13px] font-semibold text-ink">{t('maskingDSLGuide.structure.title')}</p>
          <p className="mt-1 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.structure.description')}</p>
        </div>
        <div className="grid gap-3 px-4 py-4 md:grid-cols-2">
          <GuideCard title="match_type">
            <p><code>exact</code>: {t('maskingDSLGuide.structure.exact')}</p>
            <p><code>regex</code>: {t('maskingDSLGuide.structure.regex')}</p>
          </GuideCard>
          <GuideCard title="mask_config">
            <p>{t('maskingDSLGuide.structure.configEmpty')} <code>{'{}'}</code></p>
            <p>{t('maskingDSLGuide.structure.configHelp')}</p>
          </GuideCard>
        </div>
        <div className="border-t border-border/80 px-4 py-4">
          <p className="text-[12px] font-semibold text-ink">{t('maskingDSLGuide.payload.title')}</p>
          <p className="mt-1 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.payload.description')}</p>
          <pre className="mt-3 overflow-x-auto rounded-md border border-border bg-panel px-3 py-2 font-mono text-[11px] leading-5 text-ink">
{`{
  "column_name": "^(email|contact_email|backup_email)$",
  "match_type": "regex",
  "mask_mode": "email",
  "mask_config": {
    "keep_local_prefix": 1,
    "keep_domain": true,
    "replacement": "****"
  }
}`}
          </pre>
          <p className="mt-2 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.payload.exactHint')}</p>
        </div>
      </section>

      <section className="rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4 py-3">
          <p className="text-[13px] font-semibold text-ink">{t('maskingDSLGuide.modesTitle')}</p>
        </div>
        <div className="grid gap-3 px-4 py-4 lg:grid-cols-2">
          {MODE_GUIDES.map((item) => (
            <div key={item.mode} className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
              <p className="text-[12px] font-semibold text-ink"><code>{item.mode}</code></p>
              <p className="mt-1 text-[12px] leading-6 text-muted">{t(`maskingDSLGuide.modes.${item.mode}.summary`)}</p>
              <ul className="mt-2 list-disc pl-5 text-[12px] leading-6 text-muted">
                {Array.from({ length: item.noteCount }, (_, index) => (
                  <li key={index}>{t(`maskingDSLGuide.modes.${item.mode}.note${index + 1}`)}</li>
                ))}
              </ul>
              <pre className="mt-3 overflow-x-auto rounded-md border border-border bg-panel px-3 py-2 font-mono text-[11px] leading-5 text-ink">
                {MASK_MODE_EXAMPLES[item.mode]}
              </pre>
            </div>
          ))}
        </div>
      </section>

      <section className="rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4 py-3">
          <p className="text-[13px] font-semibold text-ink">{t('maskingDSLGuide.examples.title')}</p>
        </div>
        <div className="grid gap-3 px-4 py-4">
          {RULE_EXAMPLES.map((example) => (
            <div key={example.titleKey} className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
              <p className="text-[12px] font-semibold text-ink">{t(`maskingDSLGuide.examples.${example.titleKey}`)}</p>
              <p className="mt-1 text-[11px] leading-5 text-muted">
                {t('maskingDSLGuide.examples.pattern')}: <code>{example.pattern}</code> / {t('maskingDSLGuide.examples.match')}: <code>{example.matchType}</code> / {t('maskingDSLGuide.examples.mode')}: <code>{example.maskMode}</code>
              </p>
              <pre className="mt-3 overflow-x-auto rounded-md border border-border bg-panel px-3 py-2 font-mono text-[11px] leading-5 text-ink">
                {example.config}
              </pre>
            </div>
          ))}
        </div>
      </section>

      <section className="rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4 py-3">
          <p className="text-[13px] font-semibold text-ink">{t('maskingDSLGuide.whitelist.title')}</p>
          <p className="mt-1 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.whitelist.description')}</p>
        </div>
        <div className="grid gap-3 px-4 py-4">
          <div className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
            <p className="text-[12px] font-semibold text-ink">{t('maskingDSLGuide.whitelist.step1Title')}</p>
            <p className="mt-1 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.whitelist.step1Description')}</p>
            <pre className="mt-3 overflow-x-auto rounded-md border border-border bg-panel px-3 py-2 font-mono text-[11px] leading-5 text-ink">
{`{
  "column_name": "^(email|contact_email|backup_email)$",
  "match_type": "regex",
  "mask_mode": "email",
  "mask_config": {
    "keep_local_prefix": 1,
    "keep_domain": true,
    "replacement": "****"
  }
}`}
            </pre>
            <p className="mt-2 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.whitelist.step1Result')}</p>
          </div>

          <div className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
            <p className="text-[12px] font-semibold text-ink">{t('maskingDSLGuide.whitelist.step2Title')}</p>
            <p className="mt-1 text-[12px] leading-6 text-muted">{t('maskingDSLGuide.whitelist.step2Description')}</p>
            <pre className="mt-3 overflow-x-auto rounded-md border border-border bg-panel px-3 py-2 font-mono text-[11px] leading-5 text-ink">
{`{
  "db_connection_id": 1,
  "database_name": "analytics",
  "table_name": "crm_contacts",
  "column_name": "email"
}`}
            </pre>
          </div>

          <div className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
            <p className="text-[12px] font-semibold text-ink">{t('maskingDSLGuide.whitelist.step3Title')}</p>
            <div className="mt-2 space-y-2 text-[12px] leading-6 text-muted">
              <p>{t('maskingDSLGuide.whitelist.result1')}</p>
              <p>{t('maskingDSLGuide.whitelist.result2')}</p>
              <p>{t('maskingDSLGuide.whitelist.result3')}</p>
            </div>
          </div>
        </div>
      </section>

      <section className="rounded-xl border border-border bg-panel shadow-soft">
        <div className="border-b border-border/80 px-4 py-3">
          <p className="text-[13px] font-semibold text-ink">{t('maskingDSLGuide.workflow.title')}</p>
        </div>
        <div className="grid gap-3 px-4 py-4 md:grid-cols-3">
          <GuideCard title={t('maskingDSLGuide.workflow.step1Title')}>
            <p>{t('maskingDSLGuide.workflow.step1Line1')}</p>
            <p>{t('maskingDSLGuide.workflow.step1Line2')}</p>
          </GuideCard>
          <GuideCard title={t('maskingDSLGuide.workflow.step2Title')}>
            <p>{t('maskingDSLGuide.workflow.step2Line1')}</p>
            <p>{t('maskingDSLGuide.workflow.step2Line2')}</p>
          </GuideCard>
          <GuideCard title={t('maskingDSLGuide.workflow.step3Title')}>
            <p>{t('maskingDSLGuide.workflow.step3Line1')}</p>
            <p>{t('maskingDSLGuide.workflow.step3Line2')}</p>
          </GuideCard>
        </div>
      </section>
    </div>
  )
}

function GuideCard({ title, children }: { title: string; children: React.ReactNode }) {
  return (
    <div className="rounded-xl border border-border bg-panel-soft/60 px-3 py-3">
      <p className="text-[12px] font-semibold text-ink">{title}</p>
      <div className="mt-2 space-y-1 text-[12px] leading-6 text-muted">{children}</div>
    </div>
  )
}
