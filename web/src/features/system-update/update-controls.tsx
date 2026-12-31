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
  Download01Icon,
  PowerIcon,
  RefreshCwIcon,
} from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import {
  getServerErrorStatus,
  requireServerSuccess,
} from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  isApplyingUpdate,
  statusKey,
  type UpdateInfo,
  type UpdateState,
} from './api'
import { useSystemUpdateStore } from './store'
import type { useSystemUpdate } from './use-system-update'

type Command = {
  action: 'download' | 'restart' | 'rollback'
  target: string
}
export function UpdateControls(props: {
  update: ReturnType<typeof useSystemUpdate>
  info?: UpdateInfo
  dockerOnly: boolean
  rollbackNoticeId?: string
  statusError: boolean
  working: boolean
}) {
  const { t } = useTranslation()
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [confirmation, setConfirmation] = useState<Command>()
  const [expected, setExpected] = useState<{ id?: string; target: string }>()
  const update = props.update
  const info = props.info
  const state = info?.state
  const phase = state?.phase
  const pending = phase === 'ready' ? state?.pending : undefined
  const previous = info?.coordinated ? undefined : state?.previous
  const rollbackUnavailable =
    confirmation?.action === 'rollback' &&
    (state?.rollback_blocked || confirmation.target !== previous)
  const staleRestart =
    confirmation?.action === 'restart' && confirmation.target !== pending
  const target = update.hasUpdate ? update.release?.tag_name : undefined
  const submit = useMutation({
    mutationFn: async (operation: Command) => {
      const command = { ...operation, channel: 'stable' }
      const proof = await verification.requestVerification({
        scope: 'system.update',
        context: command,
        title: t('Verify system update'),
        description: t('Confirm the operation for {{version}}.', {
          version: command.target,
        }),
      })
      if (!proof) return
      let res
      try {
        res = await api.post('/api/system-update/', command, {
          headers: { 'X-Security-Proof': proof.proof_token },
        })
      } catch (error) {
        // A switch can drop the response after the manager accepted the command.
        // Read status again. Never repeat a command or reuse its proof.
        const status = getServerErrorStatus(error)
        if (!info?.coordinated || (status && status < 500)) throw error
        return { state: undefined }
      }
      return { state: requireServerSuccess(res.data).data as UpdateState }
    },
    onSuccess: async (result, command) => {
      if (!result) return
      await queryClient.cancelQueries({ queryKey: statusKey })
      const next = result.state
      if (next) {
        queryClient.setQueryData<UpdateInfo>(
          statusKey,
          (old) => old && { ...old, state: next }
        )
      }
      if (command.action !== 'download') {
        setExpected({ target: command.target, id: next?.id })
      }
      await queryClient.invalidateQueries({ queryKey: statusKey })
    },
    retry: false,
    networkMode: 'always',
  })
  useEffect(() => {
    if (
      !expected ||
      props.statusError ||
      (expected.id && state?.id !== expected.id) ||
      phase !== 'succeeded' ||
      info?.version !== expected.target
    ) {
      return
    }
    useSystemUpdateStore.setState({ snapshot: null })
    window.location.reload()
  }, [expected, info?.version, state?.id, phase, props.statusError])
  const disabled =
    props.working || submit.isPending || props.statusError || !update.online
  const canInstall =
    (info?.managed || info?.coordinated) &&
    info.enabled &&
    isRoot &&
    !props.statusError &&
    phase !== 'recovery_failed'
  const canIgnore =
    !props.working &&
    !pending &&
    update.release &&
    (update.hasUpdate || update.comparison === null || update.isIgnored)
  const downloading = phase === 'downloading'
  const restarting = isApplyingUpdate(phase)
  const restartLabel = info?.coordinated
    ? t('Install update')
    : t('Restart service')
  let confirmationDescription = t(
    'Back up the database first. Requests may be interrupted. The page will reload when the service is ready. Rolling back the application does not restore the database.'
  )
  if (info?.coordinated) {
    confirmationDescription = t(
      'Expect a short outage. The updater automatically backs up databases, configuration, runtime state and customer web apps before switching all four services. It then updates and checks installed private gateways. A failed backup stops the update. If switching or synchronization fails, the updater attempts to restore the backup. Manual rollback is unavailable.'
    )
  } else if (confirmation?.action === 'rollback' && state?.rollback_blocked) {
    confirmationDescription = t(
      'This version does not support rolling back to the previous version.'
    )
  }
  const showDownload =
    canInstall &&
    (downloading ||
      (target &&
        !update.checking &&
        !update.snapshot?.error &&
        info.version === update.currentVersion))
  return (
    <>
      {submit.data &&
        !submit.data.state &&
        !props.statusError &&
        (phase === 'idle' ||
          (pending && submit.variables?.action === 'restart')) && (
          <p role='status' className='text-muted-foreground w-full text-sm'>
            {t(
              'The server did not confirm the request. Check the update status before trying again.'
            )}
          </p>
        )}
      {canIgnore && (
        <Button
          variant='ghost'
          size='sm'
          className='text-muted-foreground me-auto'
          onClick={() => update.setIgnored(!update.isIgnored)}
        >
          {update.isIgnored
            ? t('Restore notifications')
            : t('Ignore this version')}
        </Button>
      )}
      {canInstall && previous && (
        <Button
          variant='outline'
          className='max-w-full min-w-0'
          disabled={disabled || state?.rollback_blocked}
          aria-describedby={props.rollbackNoticeId}
          onClick={() =>
            setConfirmation({ action: 'rollback', target: previous })
          }
        >
          <span className='truncate'>
            {t('Roll back to {{version}}', { version: previous })}
          </span>
        </Button>
      )}
      {canInstall && (
        <Button
          variant={pending ? 'default' : 'outline'}
          disabled={disabled || !pending}
          onClick={() =>
            pending && setConfirmation({ action: 'restart', target: pending })
          }
        >
          {restarting ? (
            <Spinner aria-hidden='true' />
          ) : (
            <HugeiconsIcon
              icon={PowerIcon}
              data-icon='inline-start'
              aria-hidden='true'
            />
          )}
          {restartLabel}
        </Button>
      )}
      {!pending &&
        !restarting &&
        (showDownload ? (
          <Button
            disabled={
              disabled || update.belowMinimum || props.dockerOnly || !target
            }
            onClick={() =>
              target && submit.mutate({ action: 'download', target })
            }
          >
            {downloading ? (
              <Spinner aria-hidden='true' />
            ) : (
              <HugeiconsIcon
                icon={Download01Icon}
                data-icon='inline-start'
                aria-hidden='true'
              />
            )}
            {downloading ? t('Updating') : t('Download update')}
          </Button>
        ) : (
          <Button
            variant='outline'
            disabled={update.checking || !update.online || props.working}
            onClick={() => void update.checkNow()}
          >
            <HugeiconsIcon
              icon={RefreshCwIcon}
              data-icon='inline-start'
              aria-hidden='true'
              className={update.checking ? 'motion-safe:animate-spin' : ''}
            />
            {t('Check for updates')}
          </Button>
        ))}
      <ConfirmDialog
        open={!!confirmation}
        disabled={
          !canInstall || disabled || rollbackUnavailable || staleRestart
        }
        onOpenChange={(open) => {
          if (!open) setConfirmation(undefined)
        }}
        title={
          info?.coordinated
            ? t('Install {{version}} on all four services?', {
                version: confirmation?.target,
              })
            : t('Restart into {{version}}?', {
                version: confirmation?.target,
              })
        }
        desc={confirmationDescription}
        confirmText={restartLabel}
        handleConfirm={() => {
          if (
            canInstall &&
            confirmation &&
            !disabled &&
            !rollbackUnavailable &&
            !staleRestart
          ) {
            submit.mutate(confirmation)
          }
          setConfirmation(undefined)
        }}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
