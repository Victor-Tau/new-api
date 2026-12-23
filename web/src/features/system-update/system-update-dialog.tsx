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
import { useState, lazy, Suspense, type ReactElement } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { ToggleGroup, ToggleGroupItem } from '@/components/ui/toggle-group'
import { formatTimestampToDate } from '@/lib/format'

import { fetchLatestSystemRelease } from './api'
import {
  compareSystemVersions,
  getSystemReleaseUrl,
  parseSystemVersion,
} from './releases'
import { UpdateControls } from './update-controls'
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
  const update = props.update
  const [selection, setSelection] = useState<string>()
  const defaultChannel =
    update.currentVersion?.match(/-(alpha|beta|rc)\./)?.[1] ?? 'stable'
  const channel = selection ?? defaultChannel
  const alternate = channel !== defaultChannel
  const selected = useQuery({
    queryKey: ['system-update-channel', channel],
    queryFn: ({ signal }) => fetchLatestSystemRelease(signal, channel),
    enabled: props.open && alternate,
    retry: false,
    meta: { errorToast: false },
  })
  const release = alternate ? selected.data : update.release
  const checking = alternate ? selected.isFetching : update.checking
  const error = alternate ? selected.isError : Boolean(update.snapshot?.error)
  const comparison = compareSystemVersions(
    update.currentVersion,
    release?.tag_name
  )
  const snapshot = update.snapshot
  const releaseUrl = release ? getSystemReleaseUrl(release) : null
  const isPrerelease =
    release &&
    (release.prerelease ||
      (parseSystemVersion(release.tag_name)?.stage ?? 3) < 3)
  const canIgnore =
    !alternate && release && (update.hasUpdate || update.comparison === null)
  let statusText = t('Updates have not been checked yet.')
  if (checking) {
    statusText = t('Checking updates...')
  } else if (release) {
    if (!alternate && update.isIgnored) {
      statusText = t('This version is ignored')
    } else if (comparison === null) {
      statusText = ''
    } else if (comparison === -1) {
      statusText = t('New version available: {{version}}', {
        version: release.tag_name,
      })
    } else {
      statusText = t('No newer version available.')
    }
  } else if (snapshot?.lastCheckedAt) {
    statusText = t('No releases found.')
  }

  return (
    <Dialog
      open={props.open}
      onOpenChange={(open) => {
        if (!open) setSelection(undefined)
        props.onOpenChange(open)
      }}
      trigger={props.trigger}
      title={t('System updates')}
      description={t(
        'Check versions, review release notes and install updates.'
      )}
      bodyClassName='space-y-4'
      footerClassName='sm:flex-wrap'
      footer={
        <>
          {(canIgnore || (!alternate && update.isIgnored)) && (
            <Button
              type='button'
              variant='ghost'
              className='sm:me-auto'
              onClick={() => update.setIgnored(!update.isIgnored)}
            >
              {update.isIgnored
                ? t('Restore notifications')
                : t('Ignore this version')}
            </Button>
          )}
          <Button
            type='button'
            variant='outline'
            disabled={checking || !update.online}
            onClick={() =>
              void (alternate ? selected.refetch() : update.checkNow())
            }
          >
            {checking ? t('Checking updates...') : t('Check again')}
          </Button>
          {releaseUrl && (
            <Button
              variant='outline'
              nativeButton={false}
              role='link'
              render={
                <a
                  href={releaseUrl}
                  target='_blank'
                  rel='noopener noreferrer'
                />
              }
            >
              {t('Go to GitHub')}
            </Button>
          )}
        </>
      }
    >
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <span className='text-muted-foreground text-sm'>
          {t('Update channel')}
        </span>
        <ToggleGroup
          aria-label={t('Update channel')}
          value={[channel]}
          onValueChange={(values) => {
            if (values[0]) setSelection(values[0])
          }}
          variant='outline'
          size='sm'
        >
          <ToggleGroupItem value='stable'>{t('Stable')}</ToggleGroupItem>
          <ToggleGroupItem value='rc'>RC</ToggleGroupItem>
          <ToggleGroupItem value='beta'>Beta</ToggleGroupItem>
          <ToggleGroupItem value='alpha'>Alpha</ToggleGroupItem>
        </ToggleGroup>
      </div>
      <dl className='grid min-w-0 gap-3 text-sm sm:grid-cols-2'>
        <div className='min-w-0'>
          <dt className='text-muted-foreground'>{t('Current version')}</dt>
          <dd className='font-medium break-all'>
            {update.currentVersion || t('Unknown version')}
          </dd>
        </div>
        <div className='min-w-0'>
          <dt className='text-muted-foreground'>{t('Latest version')}</dt>
          <dd className='flex flex-wrap items-center gap-2 font-medium break-all'>
            {release?.tag_name || t('Unknown')}
            {isPrerelease && (
              <Badge variant='warning'>{t('Pre-release')}</Badge>
            )}
          </dd>
        </div>
        {release?.published_at && (
          <div>
            <dt className='text-muted-foreground'>{t('Published at')}</dt>
            <dd>
              {formatTimestampToDate(
                Date.parse(release.published_at),
                'milliseconds'
              )}
            </dd>
          </div>
        )}
      </dl>
      {props.open && (
        <UpdateControls
          channel={channel}
          dockerOnly={comparison === -1 && release?.docker_only}
          target={
            comparison === -1 && !checking && !error
              ? release?.tag_name
              : undefined
          }
        />
      )}
      {statusText && !error && (
        <p role='status' aria-live='polite' className='text-sm'>
          {statusText}
        </p>
      )}
      {!update.online && (
        <Alert>
          <AlertDescription>
            {t('You are offline. Updates will be checked when you reconnect.')}
          </AlertDescription>
        </Alert>
      )}
      {error && (
        <Alert variant='destructive'>
          <AlertDescription>
            {getUpdateErrorMessage(
              (!alternate && snapshot?.error) || 'network',
              t
            )}
            {release && (
              <p>{t('Showing the last successfully checked release.')}</p>
            )}
          </AlertDescription>
        </Alert>
      )}
      {props.open && release && (
        <>
          <h3 className='text-sm font-medium'>{t('Release notes')}</h3>
          <Suspense fallback={<Skeleton className='h-24 w-full' />}>
            {release.body ? (
              <ReleaseMarkdown baseUrl={releaseUrl ?? undefined}>
                {release.body}
              </ReleaseMarkdown>
            ) : (
              <p className='text-muted-foreground text-sm'>
                {t('No release notes provided.')}
              </p>
            )}
          </Suspense>
        </>
      )}
    </Dialog>
  )
}
