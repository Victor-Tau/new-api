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
import { ArrowUpCircle, Download, Pencil, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  probeGateway,
  type Gateway,
  type GatewayCommand,
  type Inventory,
} from '../api'
import { GatewayData } from './gateway-data'
import { TransportPanel } from './transport-panel'

export function GatewayPanel(props: {
  inventory: Inventory
  server: Gateway
  pending: boolean
  canEdit: boolean
  edit: () => void
  confirm: (command: GatewayCommand) => void
}) {
  const { t } = useTranslation()
  const server = props.server
  const inventory = props.inventory
  const allowed = inventory.aliases.includes(server.alias)
  const remote = useQuery({
    queryKey: ['cpr-probe', server.alias, server.last_at, server.last_result],
    queryFn: ({ signal }) => probeGateway(server.alias, signal),
    enabled: allowed && !server.busy,
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    meta: { errorToast: false },
  })
  const status = remote.data
  const locked = server.busy || remote.isFetching || props.pending
  const deploying = inventory.gateways.some((gateway) => gateway.busy)
  const missing = status?.state === 'missing'
  const current =
    status?.state === 'active' &&
    !!inventory.sha256 &&
    status.sha256 === inventory.sha256
  const states = {
    active: t('Active'),
    inactive: t('Inactive'),
    failed: t('Failed'),
    missing: t('Not installed'),
    unknown: t('Unknown'),
  }
  const results: Record<string, string> = {
    running: t('In progress'),
    success: t('Success'),
    busy: t('Gateway operation in progress'),
    ssh_failed: t('Gateway SSH connection failed'),
    preflight_failed: t('Remote prerequisites not met'),
    rolled_back: t('Rolled back'),
    rollback_failed: t('Rollback failed'),
    failed: t('Failed'),
    local_failed: t(
      'Cannot write the local gateway settings. Check the New API data volume.'
    ),
    sync_failed: t(
      'Could not confirm matching settings. Refresh the gateway status and sync again.'
    ),
    timeout: t('Gateway operation timed out'),
  }
  const actions: Record<string, string> = {
    deploy: t('Deploy'),
    update: t('Sync update'),
    configure: t('Save and sync'),
    clear: t('Clear cache'),
  }
  const lastAction = actions[server.last_action]

  return (
    <div className='min-w-0 space-y-5'>
      <section className='bg-card space-y-3 rounded-xl border p-4'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <h3 className='min-w-0 font-semibold break-all'>{server.alias}</h3>
          <div className='flex items-center gap-1'>
            <Button
              size='sm'
              variant='ghost'
              disabled={!props.canEdit || locked}
              onClick={props.edit}
            >
              <Pencil aria-hidden='true' />
              {t('Change server')}
            </Button>
            <Button
              size='sm'
              variant='ghost'
              className='text-destructive'
              disabled={locked}
              onClick={() =>
                props.confirm({
                  action: 'remove',
                  alias: server.alias,
                  replacement: '',
                  sha256: '',
                })
              }
            >
              <Trash2 aria-hidden='true' />
              {t('Remove')}
            </Button>
          </div>
        </div>
        {server.last_action && (
          <p
            className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'
            role='status'
          >
            {lastAction}
            <StatusBadge
              label={results[server.last_result] ?? t('Unknown')}
              variant={server.last_result === 'success' ? 'success' : 'warning'}
              copyable={false}
            />
            {server.last_at > 0 && formatTimestamp(server.last_at)}
          </p>
        )}
        {!allowed && (
          <Alert variant='destructive'>
            <AlertDescription>{t('SSH alias unavailable')}</AlertDescription>
          </Alert>
        )}
        {server.busy && (
          <LoadingState inline message={t('Gateway operation in progress')} />
        )}
        {allowed && !server.busy && remote.isPending && (
          <LoadingState inline message={t('Checking server over SSH…')} />
        )}
        {allowed && !server.busy && remote.isError && (
          <ErrorState
            className='min-h-32'
            description={getServerErrorMessage(remote.error)}
            onRetry={() => void remote.refetch()}
          />
        )}
        {allowed && !server.busy && remote.isSuccess && status && (
          <div className='flex flex-wrap items-center justify-between gap-3 border-t pt-3'>
            <div className='min-w-0 space-y-1'>
              <div className='flex flex-wrap items-center gap-2'>
                <StatusBadge
                  label={states[status.state]}
                  variant={status.state === 'active' ? 'success' : 'neutral'}
                  copyable={false}
                />
                {status.version && (
                  <span className='text-sm'>{status.version}</span>
                )}
                {current && (
                  <span className='text-success text-xs'>
                    {t('Up to date')}
                  </span>
                )}
              </div>
              {status.sha256 && (
                <div className='text-muted-foreground flex items-center gap-1 text-xs'>
                  <code title={status.sha256}>
                    SHA-256 {status.sha256.slice(0, 12)}…
                  </code>
                  <CopyButton
                    className='size-6'
                    value={status.sha256}
                    aria-label={t('Copy installed digest')}
                  />
                </div>
              )}
            </div>
            <Button
              disabled={
                locked ||
                deploying ||
                current ||
                !inventory.available ||
                !inventory.sha256 ||
                (!missing && !status.sha256)
              }
              onClick={() =>
                props.confirm({
                  action: missing ? 'deploy' : 'update',
                  alias: server.alias,
                  replacement: '',
                  sha256: inventory.sha256,
                })
              }
            >
              {missing ? (
                <Download aria-hidden='true' />
              ) : (
                <ArrowUpCircle aria-hidden='true' />
              )}
              {missing ? t('Deploy') : t('Sync update')}
            </Button>
          </div>
        )}
      </section>
      {allowed && !server.busy && remote.isSuccess && status && (
        <>
          {status.state === 'active' && (
            <TransportPanel
              key={JSON.stringify([
                server.alias,
                status.transport,
                status.transport_status,
              ])}
              server={server.alias}
              status={status}
              disabled={locked || deploying}
              confirm={props.confirm}
            />
          )}
          <GatewayData key={server.alias} status={status} />
        </>
      )}
    </div>
  )
}
