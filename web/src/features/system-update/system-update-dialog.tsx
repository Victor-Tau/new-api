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
import { CircleArrowUp01Icon } from '@hugeicons/core-free-icons'
import { HugeiconsIcon } from '@hugeicons/react'
import { useQuery } from '@tanstack/react-query'
import { lazy, Suspense, useId, type ReactElement } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { ScrollArea } from '@/components/ui/scroll-area'
import { Skeleton } from '@/components/ui/skeleton'
import { formatTimestampToDate } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import { siteKind } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

import {
  isApplyingUpdate,
  isUpdateRunning,
  updateStatusQueryOptions,
} from './api'
import { GatewayVersions } from './gateway-versions'
import { getSystemReleaseUrl } from './releases'
import { UpdateControls } from './update-controls'
import { UpdateProgress } from './update-progress'
import { UpdateSummary } from './update-summary'
import {
  getUpdateErrorMessage,
  type useSystemUpdate,
} from './use-system-update'

const ReleaseMarkdown = lazy(() =>
  import('@/components/ui/markdown').then((module) => ({
    default: module.Markdown,
  }))
)

type SystemUpdateDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  trigger: ReactElement
  update: ReturnType<typeof useSystemUpdate>
}

export function SystemUpdateDialog(props: SystemUpdateDialogProps) {
  const { t } = useTranslation()
  const user = useAuthStore((state) => state.auth.user)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const update = props.update
  const release = update.release
  const status = useQuery({
    ...updateStatusQueryOptions,
    enabled: props.open,
    refetchInterval: (query) => {
      const phase = query.state.data?.state.phase
      return isUpdateRunning(phase) || query.state.status === 'error'
        ? 1200
        : 5000
    },
    staleTime: 0,
  })
  // Retain the last progress log during a switch, but block every operation
  // until the status endpoint confirms the current deployment again.
  const info = status.data
  const state = info?.state
  const noticeId = useId()
  const rollbackNoticeId =
    !info?.coordinated && state?.previous && state.rollback_blocked
      ? noticeId
      : undefined
  const phase = state?.phase
  const working = isUpdateRunning(phase)
  const applying = isApplyingUpdate(phase)
  const managed = info?.coordinated || info?.managed
  const dockerOnly =
    update.legacyDockerOnly ||
    (info?.coordinated === true && release?.docker_only === true)
  const manualUpdateMessage = info?.coordinated
    ? t(
        'This release requires a manual upgrade of all four services and both customer web apps.'
      )
    : t('This version requires a Docker image upgrade. See the release notes.')
  const error = update.snapshot?.error
  const releaseUrl = release ? getSystemReleaseUrl(release) : undefined
  const showReleaseNotice =
    managed &&
    info?.enabled &&
    !status.isError &&
    update.hasUpdate &&
    (!state?.pending || state.pending === release?.tag_name)
  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      trigger={props.trigger}
      title={
        <>
          <span className='bg-success/10 text-success absolute start-0 top-0 grid size-10 place-items-center rounded-xl'>
            <HugeiconsIcon
              icon={CircleArrowUp01Icon}
              className='size-5'
              aria-hidden='true'
            />
          </span>
          {t('System updates')}
        </>
      }
      description={t(
        'Check versions, review release notes and install updates.'
      )}
      contentClassName='w-[calc(100%-2rem)] sm:max-w-3xl'
      headerClassName='relative gap-1.5 ps-13 pe-6'
      descriptionClassName='text-balance'
      titleClassName='text-lg leading-tight font-semibold'
      bodyClassName='grid grid-cols-1 gap-3.5'
      footerClassName='flex-row flex-wrap items-center justify-end border-0 bg-transparent pt-0 sm:pt-0'
      footer={
        props.open && (
          <UpdateControls
            update={update}
            info={info}
            dockerOnly={dockerOnly}
            rollbackNoticeId={rollbackNoticeId}
            working={working}
            statusError={status.isError}
          />
        )
      }
    >
      <section className='bg-muted/60 grid min-w-0 grid-cols-1 gap-4 rounded-xl p-4'>
        <UpdateSummary
          update={update}
          info={info}
          loading={status.isLoading}
          statusError={status.isError}
          releaseUrl={releaseUrl}
        />
        {info && !managed && !status.isError && (
          <Alert>
            <AlertDescription>
              {t(
                'This deployment has no update manager. Manually upgrade all four services and the customer web apps together.'
              )}{' '}
              <a
                href='https://github.com/Victor-Tau/new-api/blob/main/docs/deployment/deployment.md#在线升级'
                target='_blank'
                rel='noopener noreferrer'
              >
                {t('Four-service upgrade guide')}
              </a>
            </AlertDescription>
          </Alert>
        )}
        {managed &&
          !info?.enabled &&
          !status.isError &&
          phase !== 'recovery_failed' && (
            <p className='text-muted-foreground'>
              {t('Online updates require a signed Docker release.')}
            </p>
          )}
        {info?.coordinated && info.enabled && !status.isError && (
          <p className='text-muted-foreground text-sm'>
            {t(
              'During download, the updater verifies the release signature, image and both web bundles. Installation briefly stops the platform, retail site, enterprise site and shared Relay for an automatic backup and coordinated switch. It also synchronizes installed private gateways and attempts recovery on failure.'
            )}
          </p>
        )}
        {managed && info?.enabled && !isRoot && (
          <p className='text-muted-foreground'>
            {t('Only the root administrator can install updates.')}
          </p>
        )}
        {rollbackNoticeId && (
          <p id={rollbackNoticeId} className='text-muted-foreground text-sm'>
            {t(
              'This version does not support rolling back to the previous version.'
            )}
          </p>
        )}
        {showReleaseNotice && (update.belowMinimum || dockerOnly) && (
          <Alert className='bg-warning/10 border-0'>
            <AlertDescription>
              {update.belowMinimum
                ? t(
                    'Update to {{version}} or later before installing this release online.',
                    { version: release?.minimum_version }
                  )
                : manualUpdateMessage}
            </AlertDescription>
          </Alert>
        )}
        {showReleaseNotice &&
          !info?.coordinated &&
          !update.belowMinimum &&
          release?.rollback_safe === false && (
            <p className='text-muted-foreground text-sm'>
              {t(
                'Back up the database before installing {{version}}. You cannot roll back to the current version after this update.',
                { version: release.tag_name }
              )}
            </p>
          )}
        {!update.online && (
          <Alert>
            <AlertDescription>
              {t(
                'You are offline. Updates will be checked when you reconnect.'
              )}
            </AlertDescription>
          </Alert>
        )}
        {status.isError && (
          <Alert
            variant={working || info?.coordinated ? 'default' : 'destructive'}
          >
            <AlertDescription>
              {working || info?.coordinated
                ? t(
                    'Connection interrupted. Checking update status automatically without resending the command.'
                  )
                : t('Cannot read update status')}
            </AlertDescription>
          </Alert>
        )}
        {error && (
          <Alert variant='destructive'>
            <AlertDescription>
              {getUpdateErrorMessage(error, t)}
              {release && (
                <p>{t('Showing the last successfully checked release.')}</p>
              )}
            </AlertDescription>
          </Alert>
        )}
      </section>
      {state &&
        phase !== 'idle' &&
        (phase !== 'succeeded' || info?.coordinated) && (
          <UpdateProgress
            state={state}
            coordinated={info?.coordinated}
            disconnected={status.isError || !update.online}
          />
        )}
      {props.open &&
        siteKind === 'platform' &&
        isRoot &&
        info &&
        phase !== 'recovery_failed' &&
        !applying &&
        update.online &&
        !status.isError && <GatewayVersions userId={user.id} />}
      {props.open && (update.checking || release?.body?.trim()) && (
        <section className='bg-muted/60 grid min-w-0 grid-cols-1 gap-2 rounded-xl px-4 py-3.5'>
          <header className='flex flex-wrap items-center justify-between gap-2'>
            <h3 className='font-bold'>{t('Release notes')}</h3>
            <span className='text-muted-foreground flex flex-wrap items-center gap-2 font-mono text-xs'>
              {release?.published_at && (
                <time
                  aria-label={t('Published at')}
                  dateTime={release.published_at}
                >
                  {formatTimestampToDate(
                    Date.parse(release.published_at),
                    'milliseconds'
                  ).slice(0, 10)}
                </time>
              )}
              {release?.tag_name}
            </span>
          </header>
          <ScrollArea
            role='region'
            aria-label={t('Release notes')}
            aria-busy={update.checking}
            className='-mx-1 max-h-40 [&_[data-slot=scroll-area-viewport]]:max-h-40'
          >
            {update.checking ? (
              <div className='grid h-36 content-start gap-3'>
                <Skeleton className='h-3 w-20' />
                <Skeleton className='h-3 w-4/5' />
                <Skeleton className='h-3 w-3/5' />
              </div>
            ) : (
              <Suspense fallback={<Skeleton className='h-24 w-full' />}>
                <ReleaseMarkdown baseUrl={releaseUrl}>
                  {release?.body ?? ''}
                </ReleaseMarkdown>
              </Suspense>
            )}
          </ScrollArea>
        </section>
      )}
    </Dialog>
  )
}
