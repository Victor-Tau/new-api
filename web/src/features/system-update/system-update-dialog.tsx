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
import { useAuthStore } from '@/stores/auth-store'

import { updateStatusQueryOptions } from './api'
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
  const isRoot = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const update = props.update
  const release = update.release
  const status = useQuery({
    ...updateStatusQueryOptions,
    enabled: props.open,
    refetchInterval: (query) => {
      const phase = query.state.data?.state.phase
      return phase === 'downloading' ||
        phase === 'starting' ||
        phase === 'restarting'
        ? 1200
        : 5000
    },
    staleTime: 0,
  })
  const info = status.isError ? undefined : status.data
  const state = info?.state
  const noticeId = useId()
  const rollbackNoticeId =
    state?.previous && state.rollback_blocked ? noticeId : undefined
  const phase = state?.phase
  const restarting = phase === 'restarting' || phase === 'starting'
  const working = phase === 'downloading' || restarting
  const error = update.snapshot?.error
  const releaseUrl = release ? getSystemReleaseUrl(release) : undefined
  const showReleaseNotice =
    info?.managed &&
    info.enabled &&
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
        {info?.managed === false && (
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
        {info?.managed && !info.enabled && (
          <p className='text-muted-foreground'>
            {t('Online updates require a signed Docker release.')}
          </p>
        )}
        {info?.managed && info.enabled && !isRoot && (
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
        {showReleaseNotice &&
          (update.belowMinimum || update.legacyDockerOnly) && (
            <Alert className='bg-warning/10 border-0'>
              <AlertDescription>
                {update.belowMinimum
                  ? t(
                      'Update to {{version}} or later before installing this release online.',
                      { version: release?.minimum_version }
                    )
                  : t(
                      'This version requires a Docker image upgrade. See the release notes.'
                    )}
              </AlertDescription>
            </Alert>
          )}
        {showReleaseNotice &&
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
          <Alert variant='destructive'>
            <AlertDescription>
              {restarting
                ? t('Waiting for {{version}} to start…', {
                    version: state?.pending,
                  })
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
      {state && phase !== 'idle' && phase !== 'succeeded' && (
        <UpdateProgress
          state={state}
          disconnected={status.isError || !update.online}
        />
      )}
    </Dialog>
  )
}
