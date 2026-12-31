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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { getEnterprise, useEnterpriseWrite } from '@/features/enterprise/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

import {
  RelayCredentialFields,
  type RelayCredential,
} from './relay-credential-fields'

const path = '/api/option/service-config'
const statusSchema = z.object({
  revision: z.string().min(1),
  origin: z.string(),
  source: z.enum(['managed', 'environment', 'missing', 'revoked']),
  count: z.number().int().nonnegative(),
  blocked: z.boolean(),
  local_block: z.boolean(),
  published: z.boolean(),
})

export function RelayCredentials(props: {
  channelId: number
  channelType: number
  fixedMode: boolean
  dirty: boolean
  disabled: boolean
  onBusyChange: (busy: boolean) => void
}) {
  const { t, i18n } = useTranslation()
  const client = useQueryClient()
  const write = useEnterpriseWrite()
  const [editing, setEditing] = useState(false)
  const [pending, setPending] = useState(false)
  const [feedback, setFeedback] = useState('')
  const [failed, setFailed] = useState(false)
  const operation = useRef<AbortController | null>(null)
  const setBusy = props.onBusyChange
  useEffect(() => {
    setBusy(editing || pending)
  }, [editing, pending, setBusy])
  useEffect(
    () => () => {
      operation.current?.abort()
      setBusy(false)
    },
    [setBusy]
  )
  const queryKey = ['relay-credentials', props.channelId]
  const query = useQuery({
    queryKey,
    queryFn: async () =>
      statusSchema.parse(
        await getEnterprise(path, {
          service: 'relay',
          channel_id: props.channelId,
        })
      ),
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    meta: { errorToast: false },
  })
  if (query.isPending) return <LoadingState />
  if (query.isError) return <ErrorState onRetry={() => void query.refetch()} />
  const status = query.data
  const blocked = status.blocked || status.local_block
  // Midjourney, MidjourneyPlus and Jimeng have no inference test endpoint.
  const reachabilityOnly = [2, 5, 51].includes(props.channelType)
  const probeNotice = reachabilityOnly
    ? t(
        'This channel only checks whether the upstream responds. Keys and inference remain unverified.'
      )
    : t(
        'A connectivity check sends a test request and may incur upstream charges.'
      )
  const probeFailure = reachabilityOnly
    ? t('No upstream response. Check the saved address and network connection.')
    : t(
        'Connection failed. Check the saved address, credentials and test model.'
      )
  const source = {
    managed: t('Managed on the relay'),
    environment: t('Deployment configuration'),
    missing: t('Not configured'),
    revoked: t('Credentials revoked'),
  }
  const actions = {
    probe: t('Check connectivity'),
    replace: status.count
      ? t('Replace credentials')
      : t('Configure credentials'),
    disable: t('Emergency disable'),
    resume: t('Resume channel'),
    revoke: t('Revoke credentials'),
  }
  const origin = status.origin || t('Custom routes')
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  async function apply(
    action: keyof typeof actions,
    credential?: RelayCredential
  ) {
    if (operation.current || props.disabled || query.isFetching) return
    if (props.dirty && (action === 'replace' || action === 'probe')) return
    const controller = new AbortController()
    operation.current = controller
    setPending(true)
    setEditing(false)
    setFeedback('')
    setFailed(false)
    try {
      // Keep the credential and proof out of React Query variables, results and errors.
      const next = await write<unknown>(
        'post',
        path,
        {
          service: 'relay',
          channel_id: props.channelId,
          revision: status.revision,
          action,
          credential,
        },
        {
          action: 'service_config',
          organizationID: 0,
          targetID: props.channelId,
          signal: controller.signal,
          description: [
            `${actions[action]} · #${props.channelId} · ${origin}`,
            action === 'probe' && probeNotice,
          ]
            .filter(Boolean)
            .join(' · '),
        }
      )
      if (controller.signal.aborted) {
        void client.invalidateQueries({ queryKey })
        return
      }
      client.setQueryData(queryKey, statusSchema.parse(next))
      setFeedback(
        action === 'probe'
          ? t('Connectivity check passed')
          : t('Relay settings saved')
      )
    } catch (error) {
      if (controller.signal.aborted) return
      if (
        error instanceof Error &&
        error.message === t('Verification cancelled')
      ) {
        return
      }
      const message =
        action === 'probe'
          ? probeFailure
          : t(
              'The relay could not confirm the change. Refresh the status before trying again.'
            )
      setFailed(true)
      setFeedback(message)
      handleServerError(error, undefined, { title: message })
    } finally {
      operation.current = null
      setPending(false)
    }
  }
  return (
    <fieldset
      disabled={pending || query.isFetching || props.disabled}
      className='grid min-w-0 gap-3 text-sm'
    >
      <legend className='sr-only'>{t('Upstream credentials')}</legend>
      <div className='flex flex-wrap items-center gap-2'>
        <Badge variant={status.count ? 'secondary' : 'warning'}>
          {source[status.source]}
        </Badge>
        <Badge variant='outline'>
          {t('Keys')} {formatNumber(status.count, locale)}
        </Badge>
        {status.blocked && <Badge variant='destructive'>{t('Disabled')}</Badge>}
        {status.published && (
          <Badge variant='secondary'>{t('Published')}</Badge>
        )}
      </div>
      <p className='text-muted-foreground break-all'>
        {t('Saved upstream address')} · {origin}
      </p>
      {props.dirty && (
        <Alert>
          <AlertDescription>
            {t(
              'Save connection changes before configuring or testing credentials.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {!status.published && (
        <p>
          {t(
            'Publish the saved channel in Model permission groups to route live traffic.'
          )}
        </p>
      )}
      {status.local_block && (
        <Alert variant='destructive'>
          <AlertDescription>
            {t(
              'The deployment also blocks this channel. Resuming here will not lift that block.'
            )}
          </AlertDescription>
        </Alert>
      )}
      {status.count === 0 &&
        (status.source === 'managed' || status.source === 'environment') && (
          <Alert variant='destructive'>
            <AlertDescription>
              {t(
                'The saved credentials do not match the channel. Replace them to enable requests.'
              )}
            </AlertDescription>
          </Alert>
        )}
      {feedback && (
        <p role={failed ? 'alert' : 'status'} className='text-sm'>
          {feedback}
        </p>
      )}
      {(query.isFetching || pending) && (
        <p role='status'>{t('Processing...')}</p>
      )}
      {!editing && (
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            size='sm'
            disabled={props.dirty}
            onClick={() => {
              setFeedback('')
              setEditing(true)
            }}
          >
            {actions.replace}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={() => {
              setFeedback('')
              setFailed(false)
              void query.refetch()
            }}
          >
            {t('Refresh')}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={!status.count || blocked || props.dirty}
            onClick={() => void apply('probe')}
          >
            {actions.probe}
          </Button>
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={() => void apply(status.blocked ? 'resume' : 'disable')}
          >
            {status.blocked ? actions.resume : actions.disable}
          </Button>
          {(status.source === 'managed' || status.source === 'environment') && (
            <Button
              type='button'
              size='sm'
              variant='destructive'
              onClick={() => void apply('revoke')}
            >
              {actions.revoke}
            </Button>
          )}
        </div>
      )}
      {editing && (
        <RelayCredentialFields
          origin={status.origin}
          type={props.channelType}
          fixedMode={props.fixedMode}
          dirty={props.dirty}
          onCancel={() => setEditing(false)}
          onSave={(credential) => void apply('replace', credential)}
        />
      )}
      {!editing && (
        <p className='text-muted-foreground text-xs'>{probeNotice}</p>
      )}
    </fieldset>
  )
}
