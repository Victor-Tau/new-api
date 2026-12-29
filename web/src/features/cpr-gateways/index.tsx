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
  useIsFetching,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { Plus, RefreshCw, Server } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { listGateways, sendCommand, type GatewayCommand } from './api'
import { GatewayPanel } from './components/gateway-panel'
import { ServerEditor, ServerRequirements } from './components/server-editor'

const listKey = ['cpr-gateways'] as const

export function CprGateways() {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const probing = useIsFetching({ queryKey: ['cpr-probe'] }) > 0
  const client = useQueryClient()
  const [selected, select] = useState('')
  const [editing, setEditing] = useState<string>()
  const [confirmation, setConfirmation] = useState<GatewayCommand>()
  const list = useQuery({
    queryKey: listKey,
    queryFn: listGateways,
    refetchInterval: (query) =>
      query.state.data?.gateways.some((server) => server.busy) ? 2000 : false,
    gcTime: 0,
    retry: false,
    meta: { errorToast: false },
  })
  const inventory = list.data
  const servers = inventory?.gateways ?? []
  const active =
    servers.find((server) => server.alias === selected) ?? servers[0]
  const free =
    inventory?.aliases.filter(
      (alias) => !servers.some((server) => server.alias === alias)
    ) ?? []
  const labels = {
    add: t('Add server'),
    edit: t('Change server'),
    remove: t('Remove'),
    deploy: t('Deploy'),
    update: t('Sync update'),
    configure: t('Save and sync'),
    clear: t('Clear cache'),
  }
  const command = useMutation({
    mutationFn: async (operation: GatewayCommand) => {
      const proof = await verification.requestVerification({
        scope: 'cpr.gateway',
        context: operation,
        title: t('Verify gateway operation'),
        description: [
          labels[operation.action],
          operation.alias,
          operation.replacement,
          operation.sha256,
          operation.transport &&
            t('Raw requests up to {{size}} MiB', {
              size: operation.transport.max_raw_mib,
            }),
          operation.transport &&
            (operation.transport.allow_cache
              ? t(
                  'Request caching enabled for up to {{seconds}} seconds ({{size}} MiB)',
                  {
                    seconds: operation.transport.ttl_seconds,
                    size: operation.transport.max_cache_mib,
                  }
                )
              : t('Request caching disabled')),
        ]
          .filter(Boolean)
          .join(' · '),
      })
      if (!proof) return false
      await sendCommand(operation, proof.proof_token)
      return true
    },
    retry: false,
    onSuccess: async (submitted, operation) => {
      if (!submitted) return
      if (
        ['deploy', 'update', 'configure', 'clear'].includes(operation.action)
      ) {
        toast.success(t('Gateway operation submitted'))
      } else {
        toast.success(t('Server list saved'))
      }
      select(operation.replacement || operation.alias)
      await client.invalidateQueries({ queryKey: listKey })
      if (operation.action === 'configure' || operation.action === 'clear') {
        await client.invalidateQueries({
          queryKey: ['cpr-probe', operation.alias],
        })
      }
    },
  })
  const submit = (operation: GatewayCommand) => {
    setConfirmation(undefined)
    setEditing(undefined)
    command.mutate(operation)
  }
  const disabled = command.isPending || !list.isSuccess
  const removing = confirmation?.action === 'remove'
  const clearing = confirmation?.action === 'clear'
  const installing =
    confirmation?.action === 'deploy' || confirmation?.action === 'update'
  function confirmDescription() {
    if (removing) {
      return t(
        'Only remove this server from the list. The remote service will keep running.'
      )
    }
    if (clearing) {
      return t(
        'Clear snapshots and local indexes for this gateway? The next request will transfer the full body.'
      )
    }
    if (confirmation?.action === 'configure') {
      return t(
        'Sync these settings to New API and restart the Rust gateway. Existing connections may be interrupted. Request caching can retain full requests including images and tool results.'
      )
    }
    return t(
      'Install the bundled gateway {{version}} on this server. Restarting the service interrupts existing connections.',
      { version: inventory?.version }
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>{t('Rust gateways')}</SectionPageLayout.Title>
        <SectionPageLayout.Actions>
          <Button
            variant='outline'
            size='icon'
            aria-label={t('Refresh')}
            disabled={list.isFetching || probing || command.isPending}
            onClick={() => {
              void list.refetch()
              void client.invalidateQueries({ queryKey: ['cpr-probe'] })
            }}
          >
            <RefreshCw
              aria-hidden='true'
              className={
                list.isFetching || probing ? 'motion-safe:animate-spin' : ''
              }
            />
          </Button>
          <Button disabled={disabled} onClick={() => setEditing('')}>
            <Plus aria-hidden='true' />
            {labels.add}
          </Button>
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          {list.isPending && <LoadingState />}
          {list.isError && (
            <ErrorState
              description={getServerErrorMessage(list.error)}
              onRetry={() => void list.refetch()}
            />
          )}
          {list.isSuccess && inventory && (
            <div className='space-y-4'>
              <div className='flex flex-wrap items-center gap-2 text-sm'>
                <span className='text-muted-foreground'>
                  {t('Bundled gateway')}
                </span>
                <Badge variant={inventory.available ? 'secondary' : 'warning'}>
                  {inventory.available
                    ? inventory.version
                    : t('Gateway package unavailable')}
                </Badge>
                {inventory.sha256 && (
                  <div className='text-muted-foreground flex items-center gap-1 text-xs'>
                    <code title={inventory.sha256}>
                      SHA-256 {inventory.sha256.slice(0, 12)}…
                    </code>
                    <CopyButton
                      value={inventory.sha256}
                      className='size-6'
                      aria-label={t('Copy package digest')}
                    />
                  </div>
                )}
                <span className='text-muted-foreground text-xs'>
                  Linux x86_64
                </span>
              </div>
              <ServerRequirements expanded={!inventory.aliases.length} />
              {active ? (
                <div className='grid min-w-0 items-start gap-4 lg:grid-cols-[16rem_minmax(0,1fr)]'>
                  <nav
                    aria-label={t('Servers')}
                    className='flex gap-2 overflow-x-auto p-1 lg:flex-col'
                  >
                    {servers.map((server) => (
                      <Button
                        key={server.alias}
                        aria-pressed={server.alias === active.alias}
                        variant={
                          server.alias === active.alias
                            ? 'secondary'
                            : 'outline'
                        }
                        className='h-auto justify-start py-3'
                        onClick={() => select(server.alias)}
                      >
                        <Server aria-hidden='true' />
                        <span className='truncate'>{server.alias}</span>
                        {server.busy && <LoadingState inline size='sm' />}
                      </Button>
                    ))}
                  </nav>
                  <GatewayPanel
                    inventory={inventory}
                    server={active}
                    pending={disabled}
                    canEdit={!!free.length}
                    edit={() => setEditing(active.alias)}
                    confirm={setConfirmation}
                  />
                </div>
              ) : (
                <EmptyState
                  icon={Server}
                  title={t('No remote servers')}
                  description={
                    free.length
                      ? t(
                          'Add a server to inspect, deploy or update its CPR gateway.'
                        )
                      : t(
                          'Choose Add server to prepare SSH and TLS for your first gateway.'
                        )
                  }
                />
              )}
            </div>
          )}
        </SectionPageLayout.Content>
      </SectionPageLayout>
      {editing !== undefined && (
        <ServerEditor
          current={editing}
          aliases={free}
          inventory={inventory}
          close={() => setEditing(undefined)}
          submit={submit}
        />
      )}
      {confirmation && (
        <ConfirmDialog
          open
          title={t('{{action}} · {{server}}', {
            action: labels[confirmation.action],
            server: confirmation.alias,
          })}
          desc={confirmDescription()}
          destructive={removing || clearing}
          disabled={
            disabled ||
            (installing &&
              (!inventory?.available ||
                inventory.sha256 !== confirmation.sha256))
          }
          onOpenChange={(open) => {
            if (!open) setConfirmation(undefined)
          }}
          confirmText={labels[confirmation.action]}
          handleConfirm={() => submit(confirmation)}
        />
      )}
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
