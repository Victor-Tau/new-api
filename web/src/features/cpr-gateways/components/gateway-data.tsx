/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { Activity, ScrollText } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StaticDataTable } from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber, formatTimestamp } from '@/lib/format'

import type { GatewayStatus } from '../api'

export function GatewayData(props: { status: GatewayStatus }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const metrics = props.status.metrics
  const labels: Record<keyof NonNullable<GatewayStatus['metrics']>, string> = {
    exchanges: t('Exchanges'),
    origin_posts: t('Origin requests'),
    misses: t('Cache misses'),
    failures: t('Failures'),
    active_uploads: t('Active uploads'),
    active_ws: t('Active WebSockets'),
    transactions: t('Transactions'),
    snapshots: t('Snapshots'),
    snapshot_bytes: t('Snapshot size'),
  }
  const events: Record<string, string> = {
    ready: t('Ready'),
    draining: t('Draining connections'),
    stopped: t('Stopped'),
    cache_cleared: t('Cache cleared'),
    deploy: t('Deploy'),
    update: t('Sync update'),
    success: t('Success'),
    rolled_back: t('Rolled back'),
    rollback_failed: t('Rollback failed'),
    failed: t('Failed'),
  }

  return (
    <>
      <section className='space-y-3'>
        <h3 className='flex items-center gap-2 font-semibold'>
          <Activity className='size-4' aria-hidden='true' />{t('Gateway statistics')}
        </h3>
        {metrics ? (
          <dl className='bg-border grid grid-cols-2 gap-px overflow-hidden rounded-xl border sm:grid-cols-3'>
            {(Object.keys(labels) as (keyof typeof labels)[]).map((key) => (
              <div className='bg-card space-y-1.5 p-4' key={key}>
                <dt className='text-muted-foreground text-xs'>{labels[key]}</dt>
                <dd className='text-xl font-semibold tracking-tight tabular-nums'>
                  {key === 'snapshot_bytes'
                    ? formatBytes(metrics[key], locale)
                    : formatNumber(metrics[key], locale)}
                </dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className='text-muted-foreground text-sm'>{t('No gateway metrics are available yet.')}</p>
        )}
      </section>
      <section className='space-y-3'>
        <h3 className='flex items-center gap-2 font-semibold'>
          <ScrollText className='size-4' aria-hidden='true' />{t('Gateway logs')}
        </h3>
        {props.status.logs.length ? (
          <StaticDataTable
            className='max-h-80 overflow-y-auto'
            tableProps={{ 'aria-label': t('Gateway logs') }}
            data={props.status.logs}
            columns={[
              { id: 'time', header: t('Time'), cell: (row) => formatTimestamp(row.at) },
              { id: 'event', header: t('Event'), cell: (row) => events[row.event] ?? row.event },
            ]}
          />
        ) : (
          <EmptyState bordered className='min-h-32' icon={ScrollText} title={t('No gateway logs yet')} />
        )}
      </section>
    </>
  )
}
