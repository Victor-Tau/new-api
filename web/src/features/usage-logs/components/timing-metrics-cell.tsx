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
import { CircleAlert } from 'lucide-react'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  dotColorMap,
  textColorMap,
  type StatusVariant,
} from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Popover,
  PopoverContent,
  PopoverTitle,
  PopoverTrigger,
} from '@/components/ui/popover'
import {
  Tooltip,
  TooltipContent,
  TooltipProvider,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber, formatUseTime } from '@/lib/format'
import { cn } from '@/lib/utils'

import type { LogErrorDetail } from '../data/schema'
import {
  firstSseMs,
  formatUsageCount,
  getFirstResponseTimeColor,
  getResponseTimeColor,
} from '../lib/format'
import { measured } from '../lib/relay-attempts'
import type { LogOtherData, RelayStages } from '../types'
import { RelayTimingDetails } from './dialogs/relay-timing-details'

/**
 * Softened fills for the full-height timing bar. The bar sits directly beside
 * dense numeric text, so the saturated `dotColorMap` tones (tuned for small
 * dots and badges) read as too high-contrast at that size; a translucent fill
 * keeps the status legible while matching the page's muted palette.
 */
const barColorMap: Record<StatusVariant, string> = {
  ...dotColorMap,
  success: 'bg-success/90',
  warning: 'bg-warning/80',
  danger: 'bg-destructive/80',
  neutral: 'bg-neutral/80',
}

interface TimingMetricsCellProps {
  isAdmin: boolean
  useTimeSec: number
  error?: LogErrorDetail
  streamStatus?: LogOtherData['stream_status']
  completionTokens: number
  frtMs?: number
  timing?: LogOtherData['timing']
  stages?: RelayStages
  isStream: boolean
  className?: string
  /**
   * `bar` (default) draws a full-height color segment beside the labels,
   * matching the dense desktop table. `dot` swaps that segment for small
   * status dots inline with each label, matching the lighter-weight status
   * indicator used elsewhere on the mobile card.
   */
  indicator?: 'bar' | 'dot'
  compact?: boolean
}

export function TimingMetricsCell(props: TimingMetricsCellProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [open, setOpen] = useState(false)
  const panelRef = useRef<HTMLDivElement>(null)
  const indicator = props.indicator ?? 'bar'
  let firstLabel = t('First SSE')
  let firstMs = firstSseMs(props.isStream, props.timing)
  if (props.isAdmin && props.isStream) {
    if (props.timing?.transport === 'ws') {
      firstLabel = t('First WS')
      firstMs = props.timing.first_event_ms
    } else if (!props.timing && props.frtMs != null && props.frtMs > 0) {
      firstLabel = t('First response (legacy)')
      firstMs = props.frtMs
    }
  }
  const firstSeconds = measured(firstMs) ? firstMs / 1000 : undefined
  const firstVariant: StatusVariant =
    firstSeconds == null ? 'neutral' : getFirstResponseTimeColor(firstSeconds)
  const totalTimeVariant = getResponseTimeColor(
    props.useTimeSec,
    props.completionTokens
  )
  const duration = (seconds: number) => {
    if (!Number.isFinite(seconds) || seconds < 0) return '—'
    if (seconds >= 60) return formatUseTime(seconds)
    if (seconds > 0 && seconds < 0.01) {
      if (seconds < 0.001) return `<${t('{{value}} ms', { value: 1 })}`
      return t('{{value}} ms', { value: formatNumber(seconds * 1000, locale) })
    }
    return t('{{value}}s', { value: formatNumber(seconds, locale) })
  }
  const totalTimeLabel = duration(props.useTimeSec)

  const labels = (
    <span
      className={cn(
        'flex min-h-8 min-w-0 flex-col justify-center gap-0.5 text-xs leading-tight',
        props.compact &&
          'min-h-0 flex-row flex-wrap items-center justify-end gap-x-2.5 gap-y-1'
      )}
    >
      {firstSeconds != null && (
        <span className='flex items-baseline gap-1.5'>
          {indicator === 'dot' && (
            <span
              aria-hidden
              className={cn(
                'size-1.5 shrink-0 rounded-full',
                dotColorMap[firstVariant]
              )}
            />
          )}
          <span className='text-muted-foreground shrink-0'>{firstLabel}</span>
          <span className={cn('tabular-nums', textColorMap[firstVariant])}>
            {duration(firstSeconds)}
          </span>
        </span>
      )}
      <span className='flex items-baseline gap-1.5'>
        {indicator === 'dot' && (
          <span
            aria-hidden
            className={cn(
              'size-1.5 shrink-0 rounded-full',
              dotColorMap[totalTimeVariant]
            )}
          />
        )}
        <span
          className={cn(
            'text-muted-foreground shrink-0',
            props.isAdmin && 'underline decoration-dotted underline-offset-2'
          )}
        >
          {t('Total duration')}
        </span>
        <span className={cn('tabular-nums', textColorMap[totalTimeVariant])}>
          {totalTimeLabel}
        </span>
      </span>
    </span>
  )

  const summary = (
    <>
      {indicator === 'bar' && (
        <span
          aria-hidden
          className='flex w-1 shrink-0 flex-col overflow-hidden rounded-full'
        >
          {firstSeconds != null && (
            <span className={cn('flex-1', barColorMap[firstVariant])} />
          )}
          <span className={cn('flex-1', barColorMap[totalTimeVariant])} />
        </span>
      )}
      {labels}
    </>
  )
  if (!props.isAdmin) {
    return (
      <span
        className={cn(
          'inline-flex min-w-0 items-stretch gap-2 px-0.5 py-0.5',
          props.className
        )}
      >
        {summary}
      </span>
    )
  }

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        onClick={(event) => event.stopPropagation()}
        render={
          <Button
            variant='ghost'
            className={cn(
              'h-auto max-w-full min-w-0 cursor-pointer items-stretch justify-start gap-2 px-0.5 py-0.5 text-left font-normal whitespace-normal',
              props.className
            )}
          />
        }
      >
        <span className='sr-only'>{t('Timing details')}</span>
        {summary}
      </PopoverTrigger>
      <PopoverContent
        onClick={(event) => event.stopPropagation()}
        ref={panelRef}
        initialFocus={panelRef}
        align='end'
        className='max-h-[min(80dvh,var(--available-height))] w-96 max-w-[calc(100vw-2rem)] overflow-y-auto overscroll-contain p-3 tabular-nums [&_[data-slot=log-detail-row]]:grid-cols-[46%_minmax(0,1fr)] [&>div]:shrink-0'
      >
        <PopoverTitle>{t('Request timeline')}</PopoverTitle>
        {open && (
          <RelayTimingDetails
            streamStatus={props.streamStatus}
            error={props.error}
            timing={props.timing}
            stages={props.stages}
            legacyDurationSec={props.useTimeSec}
            legacyFirstMs={props.timing ? undefined : firstMs}
          />
        )}
      </PopoverContent>
    </Popover>
  )
}

interface StreamTpsCellProps {
  isStream: boolean
  compact?: boolean
  /** Task logs are asynchronous jobs; stream vs non-stream does not apply. */
  isTask?: boolean
  /** The task request returned its result inline, so it is a synchronous call. */
  isSyncTask?: boolean
  tokensPerSecond?: number | null
  streamStatus?: LogOtherData['stream_status']
  className?: string
}

export function StreamTpsCell(props: StreamTpsCellProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const showStreamError =
    props.isStream && props.streamStatus && props.streamStatus.status !== 'ok'
  const tpsLabel =
    props.tokensPerSecond != null
      ? `${formatUsageCount(Math.round(props.tokensPerSecond), locale)} t/s`
      : '—'
  let streamLabel = props.isStream ? t('Stream') : t('Non-stream')
  if (props.isTask) {
    streamLabel = props.isSyncTask ? t('Sync') : t('Async')
  }

  return (
    <div
      className={cn(
        'flex shrink-0 flex-col items-start justify-center gap-0.5 text-xs leading-tight',
        props.compact && 'flex-row flex-wrap items-center gap-1.5',
        props.className
      )}
    >
      <span
        className={cn(
          'inline-flex items-center gap-1 font-medium',
          props.isStream ? 'text-info' : 'text-muted-foreground'
        )}
      >
        {streamLabel}
        {showStreamError && (
          <TooltipProvider>
            <Tooltip>
              <TooltipTrigger
                render={<CircleAlert className='text-destructive size-3' />}
              />
              <TooltipContent>
                <div className='space-y-0.5 text-xs'>
                  <p>
                    {t('Stream Status')}: {t('Error')}
                  </p>
                  <p>{props.streamStatus?.end_reason || 'unknown'}</p>
                  {(props.streamStatus?.error_count ?? 0) > 0 && (
                    <p>
                      {t('Soft Errors')}:{' '}
                      {formatUsageCount(
                        props.streamStatus?.error_count,
                        locale
                      )}
                    </p>
                  )}
                </div>
              </TooltipContent>
            </Tooltip>
          </TooltipProvider>
        )}
      </span>
      {(!props.compact ||
        (props.isStream && props.tokensPerSecond != null)) && (
        <span className='text-muted-foreground/60 px-0.5 tabular-nums'>
          {tpsLabel}
        </span>
      )}
    </div>
  )
}
