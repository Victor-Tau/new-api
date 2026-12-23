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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Progress } from '@/components/ui/progress'
import { Spinner } from '@/components/ui/spinner'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { getUpdateInfo, type UpdateInfo, type UpdateState } from './api'
import { useSystemUpdateStore } from './store'

type Command = {
  action: 'download' | 'restart' | 'rollback'
  target: string
  channel: string
}
const statusKey = ['system-update-status']
export function UpdateControls(props: {
  channel: string
  target?: string
  dockerOnly?: boolean
}) {
  const { t } = useTranslation()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [confirmation, setConfirmation] = useState<Command>()
  const [expected, setExpected] = useState<{ id?: string; target: string }>()
  const status = useQuery({
    queryKey: statusKey,
    queryFn: getUpdateInfo,
    refetchInterval: (query) => {
      if (
        (expected &&
          query.state.data?.state.phase !== 'rolled_back' &&
          query.state.data?.state.phase !== 'failed') ||
        query.state.data?.state.phase === 'downloading'
      ) {
        return 1200
      }
      return 5000
    },
    refetchOnMount: 'always',
    meta: { errorToast: false },
    retry: false,
  })
  const info = status.data
  const state = info?.state
  const pending = state?.pending
  const previous = state?.previous
  const phase = state?.phase
  const working =
    phase === 'downloading' || phase === 'restarting' || phase === 'starting'
  const submit = useMutation({
    mutationFn: async (command: Command) => {
      const proof = await verification.requestVerification({
        scope: 'system.update',
        context: command,
        title: t('Verify system update'),
        description: t('Confirm the operation for {{version}}.', {
          version: command.target,
        }),
      })
      if (!proof) return
      const res = await api.post('/api/system-update/', command, {
        headers: { 'X-Security-Proof': proof.proof_token },
      })
      return requireServerSuccess(res.data).data as UpdateState
    },
    onSuccess: (result, command) => {
      if (!result) return
      queryClient.setQueryData<UpdateInfo>(
        statusKey,
        (old) => old && { ...old, state: result }
      )
      if (command.action !== 'download') {
        setExpected({ target: command.target, id: result.id })
      }
      void status.refetch()
    },
    retry: false,
  })
  useEffect(() => {
    if (
      !expected ||
      state?.id !== expected.id ||
      phase !== 'succeeded' ||
      info?.version !== expected.target
    ) {
      return
    }
    useSystemUpdateStore.setState({ snapshot: null })
    window.location.reload()
  }, [expected, info?.version, state?.id, phase])
  const disabled = working || submit.isPending || status.isError
  const messages = {
    idle: '',
    downloading: t('Downloading and verifying the update…'),
    ready: t('Ready to restart into {{version}}', { version: state?.pending }),
    restarting: t('Restarting the service…'),
    starting: t('Checking service health…'),
    succeeded: t('Update completed'),
    failed: t('Update failed. Check the Docker logs before retrying.'),
    rolled_back: t('Startup failed. The previous version was restored.'),
  }
  let message = phase ? messages[phase] : ''
  if (status.isError) message = t('Cannot read update status')
  if (expected && (status.isError || working)) {
    message = t('Waiting for {{version}} to start…', {
      version: expected.target,
    })
  }
  return (
    <>
      <div className='bg-muted/40 space-y-3 rounded-lg border p-3 text-sm'>
        <div className='flex flex-wrap items-center justify-between gap-2'>
          <span className='font-medium'>{t('Application update')}</span>
          {info && (
            <span className='text-muted-foreground text-xs'>
              {info.managed ? 'Docker' : t('Development build')} ·{' '}
              {info.commit?.slice(0, 8) || info.version}
            </span>
          )}
        </div>
        {info?.built_at && (
          <p className='text-muted-foreground text-xs'>
            {t('Build time')} · {info.built_at}
          </p>
        )}
        {message && (
          <p role='status' className='flex items-center gap-2'>
            {working && <Spinner />}
            {message}
          </p>
        )}
        {phase === 'downloading' && (
          <Progress
            aria-label={t('Download update')}
            value={state?.progress ?? 0}
          />
        )}
        {info && !info.enabled && (
          <p>{t('Online updates require a signed Docker release.')}</p>
        )}
        {info?.enabled && !isRoot && (
          <p>{t('Only the root administrator can install updates.')}</p>
        )}
        {info?.enabled && props.dockerOnly && !pending && (
          <p>
            {t(
              'This version requires a Docker image upgrade. See the release notes.'
            )}
          </p>
        )}
        {info?.enabled && isRoot && (
          <div className='flex flex-wrap gap-2'>
            {phase === 'ready' && pending ? (
              <Button
                onClick={() =>
                  setConfirmation({
                    action: 'restart',
                    target: pending,
                    channel: props.channel,
                  })
                }
                disabled={disabled}
              >
                {t('Restart service')}
              </Button>
            ) : (
              <Button
                disabled={disabled || props.dockerOnly || !props.target}
                onClick={() =>
                  props.target &&
                  submit.mutate({
                    action: 'download',
                    target: props.target,
                    channel: props.channel,
                  })
                }
              >
                {t('Download update')}
              </Button>
            )}
            {previous && (
              <Button
                variant='outline'
                disabled={disabled}
                onClick={() =>
                  setConfirmation({
                    action: 'rollback',
                    target: previous,
                    channel: props.channel,
                  })
                }
              >
                {t('Roll back to {{version}}', { version: previous })}
              </Button>
            )}
          </div>
        )}
      </div>
      <ConfirmDialog
        open={!!confirmation}
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined)
        }}
        title={t('Restart into {{version}}?', {
          version: confirmation?.target,
        })}
        desc={t(
          'Back up the database first. Requests may be interrupted. The page will reload when the service is ready. Rolling back the application does not restore the database.'
        )}
        confirmText={t('Restart service')}
        handleConfirm={() => {
          if (confirmation) submit.mutate(confirmation)
          setConfirmation(undefined)
        }}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
