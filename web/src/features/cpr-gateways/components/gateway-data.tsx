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

import {
  DataTablePagination,
  StaticDataTable,
  useDataTable,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { savings } from '@/features/usage-logs/lib/transfer'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber, formatTimestamp } from '@/lib/format'

import type { GatewayStatus } from '../api'

type Metric =
  | Exclude<
      keyof NonNullable<GatewayStatus['metrics']>,
      'raw_bytes' | 'wire_bytes'
    >
  | 'traffic_savings'

export function GatewayData(props: { status: GatewayStatus }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const metrics = props.status.metrics
  const labels: Record<Metric, string> = {
    exchanges: t('Exchanges'),
    origin_posts: t('Origin requests'),
    misses: t('Cache misses'),
    failures: t('Failures'),
    active_uploads: t('Active uploads'),
    active_ws: t('Active WebSockets'),
    transactions: t('Transactions'),
    snapshots: t('Current snapshots'),
    delta_transfers: t('Delta transfers'),
    full_transfers: t('Full transfers'),
    cache_hits: t('Cache hit rate'),
    saved_bytes: t('Actual traffic saved'),
    traffic_savings: t('Traffic savings percentage'),
    snapshot_bytes: t('Current cache usage'),
  }
  const { table } = useDataTable({
    data: props.status.logs,
    columns: [{ accessorKey: 'at' }, { accessorKey: 'event' }],
    initialPagination: { pageIndex: 0, pageSize: 5 },
    columnVisibilityStorageKey: false,
    columnSizingStorageKey: false,
    enableSorting: false,
    manualFiltering: true,
    withSortedRowModel: false,
  })
  function display(key: keyof typeof labels) {
    if (
      props.status.has_transfer_metrics === false &&
      [
        'cache_hits',
        'delta_transfers',
        'full_transfers',
        'saved_bytes',
        'traffic_savings',
      ].includes(key)
    ) {
      return '—'
    }
    if (key === 'traffic_savings') {
      return savings(
        {
          original_bytes: metrics?.raw_bytes,
          encoded_bytes: metrics?.wire_bytes,
        },
        locale,
        t
      )
    }
    const value = metrics?.[key]
    if (value == null || !metrics) return '—'
    if (key === 'cache_hits') {
      const lookups = value + metrics.misses
      return lookups ? `${formatNumber((100 * value) / lookups, locale)}%` : '—'
    }
    if (key === 'snapshot_bytes' || key === 'saved_bytes') {
      return formatBytes(value, locale)
    }
    return formatNumber(value, locale)
  }
  const events: Record<string, string> = {
    ready: t('Ready'),
    configure: t('Save and sync'),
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
          <Activity className='size-4' aria-hidden='true' />
          {t('Gateway statistics')}
        </h3>
        {metrics ? (
          <dl className='bg-border grid grid-cols-2 gap-px overflow-hidden rounded-xl border sm:grid-cols-3'>
            {(Object.keys(labels) as (keyof typeof labels)[]).map((key) => (
              <div className='bg-card space-y-1.5 p-4' key={key}>
                <dt className='text-muted-foreground text-xs'>{labels[key]}</dt>
                <dd className='text-xl font-semibold tracking-tight tabular-nums'>
                  {display(key)}
                </dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className='text-muted-foreground text-sm'>
            {t('No gateway metrics are available yet.')}
          </p>
        )}
      </section>
      <section
        aria-label={t('Gateway logs')}
        className='bg-card flex h-96 flex-col gap-3 rounded-xl border p-4'
      >
        <h3 className='flex items-center gap-2 font-semibold'>
          <ScrollText className='size-4' aria-hidden='true' />
          {t('Gateway logs')}
        </h3>
        {props.status.logs.length ? (
          <StaticDataTable
            className='min-h-0 flex-1 overflow-auto'
            tableClassName='[&_td]:h-10 [&_td]:py-1'
            tableProps={{ 'aria-label': t('Gateway logs') }}
            data={table.getRowModel().rows.map((row) => row.original)}
            columns={[
              {
                id: 'time',
                header: t('Time'),
                cell: (row) => formatTimestamp(row.at),
              },
              {
                id: 'event',
                header: t('Event'),
                cell: (row) => events[row.event] ?? row.event,
              },
            ]}
          />
        ) : (
          <EmptyState
            bordered
            className='min-h-0 flex-1'
            icon={ScrollText}
            title={t('No gateway logs yet')}
          />
        )}
        <DataTablePagination table={table} compact />
      </section>
    </>
  )
}
