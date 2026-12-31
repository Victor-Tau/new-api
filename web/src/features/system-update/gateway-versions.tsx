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

import { LoadingState } from '@/components/loading-state'
import { StatusBadge, type StatusVariant } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { ScrollArea } from '@/components/ui/scroll-area'
import {
  listGateways,
  probeGateway,
  type Gateway,
  type GatewayStatus,
} from '@/features/cpr-gateways/api'

type GatewayVersion = {
  alias: string
  state: GatewayStatus['state'] | 'unavailable' | 'busy' | 'probe_failed'
  version?: string
}

async function readGatewayVersions(
  signal: AbortSignal
): Promise<GatewayVersion[]> {
  try {
    const { gateways, aliases } = await listGateways()
    const allowed = new Set(aliases)
    const probe = async (gateway: Gateway): Promise<GatewayVersion> => {
      const alias = gateway.alias
      if (gateway.busy) return { alias, state: 'busy' }
      if (!allowed.has(alias)) return { alias, state: 'unavailable' }
      try {
        const status = await probeGateway(alias, signal)
        // Only an active remote service can supply a running version. The
        // inventory version describes the bundled binary on the platform.
        const version =
          status.state === 'active' ? status.version?.trim() : undefined
        return { alias, state: status.state, version }
      } catch {
        signal.throwIfAborted()
        return { alias, state: 'probe_failed' }
      }
    }
    const rows: GatewayVersion[] = []
    // GatewayManager permits at most four simultaneous SSH probes.
    for (let i = 0; i < gateways.length; i += 4) {
      signal.throwIfAborted()
      rows.push(...(await Promise.all(gateways.slice(i, i + 4).map(probe))))
    }
    return rows
  } catch {
    signal.throwIfAborted()
    // Keep a gateway failure local to this section, including HTTP 500.
    throw new Error('Gateway inventory unavailable')
  }
}

export function GatewayVersions(props: { userId: number }) {
  const { t } = useTranslation()
  const versions = useQuery({
    queryKey: ['system-update-gateway-versions', props.userId],
    queryFn: ({ signal }) => readGatewayVersions(signal),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const states: Record<
    GatewayVersion['state'],
    { label: string; variant: StatusVariant }
  > = {
    active: { label: t('Active'), variant: 'success' },
    inactive: { label: t('Inactive'), variant: 'neutral' },
    failed: { label: t('Failed'), variant: 'danger' },
    missing: { label: t('Not installed'), variant: 'neutral' },
    unknown: { label: t('Gateway status unknown'), variant: 'warning' },
    busy: { label: t('Gateway operation in progress'), variant: 'info' },
    unavailable: { label: t('SSH alias unavailable'), variant: 'warning' },
    probe_failed: { label: t('Gateway probe failed'), variant: 'danger' },
  }
  return (
    <section
      className='bg-muted/60 grid min-w-0 gap-2 rounded-xl px-4 py-3'
      aria-label={t('Private gateway versions')}
    >
      <header className='flex items-center justify-between gap-2'>
        <h3 className='font-bold'>{t('Private gateway versions')}</h3>
        <Button
          variant='ghost'
          size='sm'
          disabled={versions.isFetching}
          onClick={() => void versions.refetch()}
          aria-label={t('Refresh gateway versions')}
        >
          {t('Refresh')}
        </Button>
      </header>
      {versions.isFetching && (
        <LoadingState inline message={t('Checking server over SSH…')} />
      )}
      {versions.isError && !versions.isFetching && (
        <p className='text-destructive text-sm'>
          {t('Could not load private gateways.')}
        </p>
      )}
      {versions.isSuccess &&
        !versions.isFetching &&
        versions.data.length === 0 && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'No private gateways are configured. The update can proceed without gateway synchronization.'
            )}
          </p>
        )}
      {versions.isSuccess &&
        !versions.isFetching &&
        versions.data.length > 0 && (
          <ScrollArea className='max-h-36 [&_[data-slot=scroll-area-viewport]]:max-h-36'>
            <ul className='divide-border divide-y'>
              {versions.data.map((row) => (
                <li
                  key={row.alias}
                  className='flex flex-wrap items-center gap-2 py-1.5 text-sm'
                >
                  <span className='me-auto font-mono wrap-anywhere'>
                    {row.alias}
                  </span>
                  {row.state === 'active' && (
                    <span className='font-mono wrap-anywhere'>
                      {row.version || t('Unknown version')}
                    </span>
                  )}
                  <StatusBadge
                    copyable={false}
                    showDot
                    label={states[row.state].label}
                    variant={states[row.state].variant}
                  />
                </li>
              ))}
            </ul>
          </ScrollArea>
        )}
    </section>
  )
}
