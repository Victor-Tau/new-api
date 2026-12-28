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
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { toIntlLocale } from '@/i18n/languages'
import { formatBytes, formatNumber } from '@/lib/format'

import { getCPRHealth, type CPRStats } from '../../api'

function TransferMetrics(props: { stats: CPRStats }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const stats = props.stats
  if (!stats.requests && !stats.preflight_rejected) {
    return (
      <p className='text-muted-foreground'>
        {t('No data in the last 15 minutes')}
      </p>
    )
  }
  const metrics = [
    [t('Requests'), formatNumber(stats.requests, locale)],
    [t('Eligible requests'), formatNumber(stats.eligible, locale)],
    [t('Active sessions'), formatNumber(stats.sessions, locale)],
    [t('Private cache hits'), formatNumber(stats.hits, locale)],
    [t('Full refills'), formatNumber(stats.refills, locale)],
    [t('Failures'), formatNumber(stats.failures, locale)],
    [
      t('Rejected before sending'),
      formatNumber(stats.preflight_rejected, locale),
    ],
    [
      t('Average time to first output (ms)'),
      stats.first_output_ms > 0
        ? formatNumber(stats.first_output_ms, locale)
        : '—',
    ],
    [t('Measured requests'), formatNumber(stats.measured, locale)],
  ]
  if (stats.measured > 0) {
    metrics.push(
      [t('Request size'), formatBytes(stats.raw_bytes, locale)],
      [t('Transferred'), formatBytes(stats.wire_bytes, locale)],
      [t('Private uploads'), formatBytes(stats.private_wire_bytes, locale)],
      [
        t('Bytes saved vs uncompressed'),
        formatBytes(stats.raw_bytes - stats.wire_bytes, locale),
      ]
    )
  }
  if (stats.observed > 0) {
    metrics.push(
      [t('Observed requests'), formatNumber(stats.observed, locale)],
      [t('Simulated hits'), formatNumber(stats.observed_hits, locale)],
      [t('Estimated reusable bytes'), formatBytes(stats.reusable_bytes, locale)],
      [
        t('Observed request size'),
        formatBytes(stats.observed_raw_bytes, locale),
      ],
      [
        t('Direct uploads observed'),
        formatBytes(stats.observed_wire_bytes, locale),
      ],
      [
        t('Estimated private uploads'),
        formatBytes(stats.estimated_private_bytes, locale),
      ],
      [
        t('Reusable share (%)'),
        formatNumber(100 * stats.reusable_bytes / stats.observed_raw_bytes, locale),
      ],
      [
        t('Direct compression savings (%)'),
        formatNumber(100 * (1 - stats.observed_wire_bytes / stats.observed_raw_bytes), locale),
      ],
      [
        t('Estimated savings vs direct (%)'),
        formatNumber(100 * (1 - stats.estimated_private_bytes / stats.observed_wire_bytes), locale),
      ]
    )
  }
  return (
    <>
      <dl
        aria-label={t('Last 15 minutes')}
        className='grid grid-cols-2 gap-3 sm:grid-cols-3'
      >
        {metrics.map(([label, value]) => (
          <div key={label}>
            <dt className='text-muted-foreground'>{label}</dt>
            <dd className='font-medium tabular-nums'>{value}</dd>
          </div>
        ))}
      </dl>
      <p className='text-muted-foreground text-xs'>
        {t('Byte totals cover completed requests with known sizes on this server.')}
        {stats.observed > 0 && (
          <>
            {' '}
            {t('Private upload estimates apply the observed compression ratio to new bytes.')}
          </>
        )}
      </p>
    </>
  )
}

export function CPRHealth(props: { channelId: number }) {
  const { t } = useTranslation()
  const health = useQuery({
    queryKey: ['channel', props.channelId, 'cpr-health'],
    queryFn: ({ signal }) => getCPRHealth(props.channelId, signal),
    enabled: false,
    retry: false,
    gcTime: 0,
    meta: { errorToast: false },
  })
  const status = health.data?.transport_status
  let statusText = t('CPR transport unavailable')
  if (status === 'ready') statusText = t('CPR transport ready · Last 15 minutes')
  if (status === 'offline') statusText = t('CPR gateway offline')
  if (status === 'invalid_profile') {
    statusText = t('Invalid CPR channel settings')
  }

  return (
    <section className='space-y-3 rounded-lg border p-4 text-sm'>
      <div className='flex flex-wrap items-center gap-2'>
        <Button
          type='button'
          variant='outline'
          disabled={health.isFetching}
          onClick={() => void health.refetch()}
        >
          {t('Check CPR transport')}
        </Button>
        <span className='text-muted-foreground'>
          {t('Checks the saved profile without calling a model.')}
        </span>
      </div>
      <div role='status' className='space-y-2'>
        {health.isFetching && t('Checking transport…')}
        {!health.isFetching && health.isError && (
          <span className='text-destructive'>{t('CPR transport unavailable')}</span>
        )}
        {!health.isFetching && health.isSuccess && (
          <>
            <p className={status === 'ready' ? undefined : 'text-destructive'}>
              {statusText}
            </p>
            <TransferMetrics stats={health.data} />
          </>
        )}
      </div>
      <p className='font-medium'>
        {t('Model tests below send generation requests and may incur charges.')}
      </p>
    </section>
  )
}
