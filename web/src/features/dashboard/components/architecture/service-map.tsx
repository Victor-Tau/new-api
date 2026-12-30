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
  AiNetworkIcon,
  Building04Icon,
  DashboardSquare01Icon,
  ReloadIcon,
  UserIcon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useQuery } from '@tanstack/react-query'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { IconBadge, type IconBadgeTone } from '@/components/ui/icon-badge'
import {
  getArchitectureCalls,
  type ArchitectureCalls,
} from '@/features/dashboard/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatCompactNumber, formatNumber } from '@/lib/format'
import {
  ENROLLMENT_REQUIRED_MESSAGE,
  getServerErrorMessage,
  getServerErrorMessageKey,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import '@/styles/service-map.css'

import { PanelWrapper } from '../ui/panel-wrapper'

function ServiceNode(props: {
  area: string
  icon: typeof UserIcon
  tone: IconBadgeTone
  name: string
  detail: string
  steps: string[]
}) {
  return (
    <div
      className={cn(
        'bg-card flex min-w-0 flex-col items-center justify-center gap-1 rounded-2xl border px-1.5 py-3 text-center shadow-xs [overflow-wrap:anywhere] @min-[43rem]:py-4',
        props.area
      )}
    >
      <IconBadge tone={props.tone} size='lg' className='[&>svg]:size-5'>
        <HugeiconsIcon icon={props.icon} strokeWidth={1.8} />
      </IconBadge>
      <div className='flex min-w-0 flex-col gap-1'>
        <strong className='text-sm font-semibold tracking-tight @max-xs:text-[13px]'>
          {props.name}
        </strong>
        <ol className='my-1 grid gap-1 text-xs'>
          {props.steps.map((step) => (
            <li
              key={step}
              className='bg-muted/60 rounded-md px-1.5 py-1 @max-xs:px-0.5'
            >
              {step}
            </li>
          ))}
        </ol>
        <span className='text-muted-foreground border-t pt-2 text-xs'>
          {props.detail}
        </span>
      </div>
    </div>
  )
}

function Connection(props: {
  area: string
  from: string
  to: string
  count: number | null | undefined
  control?: boolean
}) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  let value: string
  if (props.count === undefined) value = t('Restricted')
  else if (props.count === null) value = t('Not available')
  else value = formatNumber(props.count, locale)
  const compact = typeof props.count === 'number' && props.count >= 100_000
  const label = t('{{from}} to {{to}} · {{value}}', {
    from: props.from,
    to: props.to,
    value,
  })
  return (
    <div
      role='img'
      aria-label={label}
      title={label}
      className={cn(
        'service-link',
        props.area,
        props.control && 'service-control'
      )}
    >
      <span
        className={cn(
          'bg-card text-foreground z-10 max-w-full rounded-full border px-2 py-1 text-center text-sm font-semibold tabular-nums @max-xs:px-1 @max-xs:text-xs shadow-xs [overflow-wrap:anywhere]',
          props.count == null && 'text-muted-foreground text-xs font-medium'
        )}
      >
        {compact ? formatCompactNumber(props.count, locale) : value}
      </span>
    </div>
  )
}

// Note: .agents/notes/implemented/feature/2026-12-30-service-map.md
function Diagram(props: { calls: ArchitectureCalls }) {
  const { t } = useTranslation()
  const platform = t('Platform service')
  const retail = t('Personal service')
  const enterprise = t('Enterprise service')
  const relay = t('Shared model service')

  return (
    <figure
      aria-label={t('System architecture')}
      className='@container mx-auto max-w-6xl'
    >
      <figcaption className='text-muted-foreground mb-5 flex flex-wrap justify-start gap-x-5 gap-y-2 text-xs'>
        <span className='flex items-center gap-2'>
          <span
            aria-hidden='true'
            className='w-6 shrink-0 border-t-2 border-dashed border-current'
          />
          {t('Management and configuration')}
        </span>
        <span className='flex items-center gap-2'>
          <span
            aria-hidden='true'
            className='border-info w-6 shrink-0 border-t-2'
          />
          {t('Relay operations')}
        </span>
      </figcaption>
      <div className='service-map'>
        <ServiceNode
          area='[grid-area:platform]'
          icon={DashboardSquare01Icon}
          tone='info'
          name={platform}
          steps={[
            t('Authorize and audit commands'),
            t('Publish model and channel settings'),
          ]}
          detail={t('Platform database')}
        />
        <Connection
          area='[grid-area:manageRetail]'
          control
          from={platform}
          to={retail}
          count={props.calls.retail?.from_platform}
        />
        <Connection
          area='[grid-area:manageEnterprise]'
          control
          from={platform}
          to={enterprise}
          count={props.calls.enterprise?.from_platform}
        />
        <Connection
          area='[grid-area:configure]'
          control
          from={platform}
          to={relay}
          count={props.calls.platform_to_relay}
        />
        <ServiceNode
          area='[grid-area:retail]'
          icon={UserIcon}
          tone='chart-4'
          name={retail}
          steps={[
            t('Verify API keys and subscriptions'),
            t('Reserve and settle charges'),
          ]}
          detail={t('Personal database')}
        />
        <ServiceNode
          area='[grid-area:enterprise]'
          icon={Building04Icon}
          tone='chart-5'
          name={enterprise}
          steps={[
            t('Check contracts and member limits'),
            t('Settle against the enterprise wallet'),
          ]}
          detail={t('Business and profile databases')}
        />
        <Connection
          area='[grid-area:retailRelay]'
          from={retail}
          to={relay}
          count={props.calls.retail?.to_relay}
        />
        <Connection
          area='[grid-area:enterpriseRelay]'
          from={enterprise}
          to={relay}
          count={props.calls.enterprise?.to_relay}
        />
        <ServiceNode
          area='[grid-area:relay]'
          icon={AiNetworkIcon}
          tone='success'
          name={relay}
          steps={[
            t('Route requests to upstream providers'),
            t('Record execution receipts'),
          ]}
          detail={t('Local configuration and receipts')}
        />
        <div
          aria-hidden='true'
          className='service-turn service-control [grid-area:startTop]'
        />
        <div
          aria-hidden='true'
          className='service-turn service-control service-bottom [grid-area:startBottom]'
        />
        <div aria-hidden='true' className='service-turn [grid-area:endTop]' />
        <div
          aria-hidden='true'
          className='service-turn service-bottom [grid-area:endBottom]'
        />
      </div>
    </figure>
  )
}

export function ServiceMap() {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const query = useQuery({
    queryKey: [
      'dashboard-architecture',
      user?.id,
      user?.permissions?.admin_permissions,
      user?.role,
    ],
    queryFn: async () =>
      requireServerSuccess(await getArchitectureCalls()).data,
    retry: false,
    meta: { errorToast: false },
    gcTime: 0,
  })
  const refresh = () => void query.refetch()
  if (query.isError) {
    return (
      <ErrorState
        title={
          getServerErrorMessageKey(query.error) === ENROLLMENT_REQUIRED_MESSAGE
            ? getServerErrorMessage(query.error)
            : t('Could not load service calls')
        }
        onRetry={refresh}
      />
    )
  }
  return (
    <PanelWrapper
      title={
        <span aria-busy={query.isFetching}>{t('Service call counts')}</span>
      }
      description={t(
        'Since each caller started, including failed attempts and retries.'
      )}
      loading={query.isPending}
      height='h-96'
      contentClassName='bg-muted/30 px-3 py-4 sm:p-8'
      headerActions={
        <Button
          variant='outline'
          size='icon'
          className='size-11'
          disabled={query.isFetching}
          aria-label={t('Refresh')}
          onClick={refresh}
        >
          <HugeiconsIcon
            icon={ReloadIcon}
            className={cn(query.isFetching && 'motion-safe:animate-spin')}
          />
        </Button>
      }
    >
      {query.data && <Diagram calls={query.data} />}
    </PanelWrapper>
  )
}
