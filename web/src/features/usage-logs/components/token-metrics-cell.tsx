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
import {
  ArrowDown02Icon,
  ArrowUp02Icon,
  DatabaseIcon,
  FloppyDiskIcon,
  InformationCircleIcon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useTranslation } from 'react-i18next'

import { QuotaDetailsPopover } from '@/components/quota-details-popover'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { UsageLog } from '../data/schema'
import { formatUsageCount, usageTokenCounts } from '../lib/format'
import type { LogOtherData } from '../types'

export function UsageCount(props: { value: number }) {
  const { i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  if (props.value <= 1000) return formatUsageCount(props.value, locale)
  const exact = formatNumber(props.value, locale)
  return (
    <span title={exact} aria-label={exact}>
      {formatUsageCount(props.value, locale)}
    </span>
  )
}

interface TokenMetricsCellProps {
  log: Pick<UsageLog, 'prompt_tokens' | 'completion_tokens'>
  other: LogOtherData | null
  compact?: boolean
}

export function TokenMetricsCell(props: TokenMetricsCellProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const counts = usageTokenCounts(props.log, props.other)
  const hasCache = counts.cacheRead > 0 || counts.cacheWrite > 0
  if (!hasCache && counts.total === 0) {
    if (props.compact) return null
    return <span className='text-muted-foreground text-xs'>-</span>
  }

  const entries = [
    {
      label: t('Input Tokens'),
      count: counts.input,
      icon: ArrowDown02Icon,
      color: 'text-[color-mix(in_oklab,var(--info)_80%,var(--foreground))]',
    },
    {
      label: t('Output Tokens'),
      count: counts.output,
      icon: ArrowUp02Icon,
      color: 'text-[color-mix(in_oklab,var(--success)_80%,var(--foreground))]',
    },
    {
      label: t('Cache Read Tokens'),
      count: counts.cacheRead,
      icon: DatabaseIcon,
      color: 'text-[color-mix(in_oklab,var(--warning)_70%,var(--foreground))]',
    },
    {
      label: t('Cache Write Tokens'),
      count: counts.cacheWrite,
      icon: FloppyDiskIcon,
      color: 'text-[color-mix(in_oklab,var(--chart-4)_70%,var(--foreground))]',
    },
  ].filter((item, index) => index < 2 || item.count > 0)
  const values = entries.map((item) => (
    <span
      key={item.label}
      className={cn('inline-flex items-center gap-0.5', item.color)}
    >
      <HugeiconsIcon icon={item.icon} strokeWidth={2} aria-hidden='true' />
      {formatUsageCount(item.count, locale)}
    </span>
  ))
  const title = t('Token Breakdown')
  const overlap =
    counts.input + counts.cacheRead + counts.cacheWrite + counts.output >
    counts.total
  return (
    <QuotaDetailsPopover
      title={title}
      triggerLabel={[
        title,
        ...entries.map(
          (item) => `${item.label} ${formatNumber(item.count, locale)}`
        ),
      ].join(' · ')}
      triggerClassName='min-h-8'
      details={entries.map((item) => ({
        label: item.label,
        value: (
          <span className={cn('font-mono font-semibold', item.color)}>
            <UsageCount value={item.count} />
          </span>
        ),
      }))}
      summary={{
        label: t('Total tokens'),
        value: <UsageCount value={counts.total} />,
      }}
      description={
        overlap
          ? t(
              'Cache reads and writes can overlap. The total uses the reported input count.'
            )
          : undefined
      }
    >
      <span
        aria-hidden='true'
        className={cn(
          'flex min-w-0 flex-wrap gap-x-3 gap-y-0.5 font-mono text-xs font-semibold tabular-nums',
          !props.compact && 'flex-col items-center'
        )}
      >
        <span className='inline-flex items-center gap-2'>
          {values.slice(0, 2)}
        </span>
        {hasCache && (
          <span className='inline-flex items-center gap-2'>
            {values.slice(2)}
          </span>
        )}
      </span>
      <HugeiconsIcon icon={InformationCircleIcon} aria-hidden='true' />
    </QuotaDetailsPopover>
  )
}
