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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { EmptyState } from '@/components/empty-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { SettingsCard } from '@/features/system-settings/components/settings-card'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { CustomerExpired, execute, type Session, type Side } from './api'

type Key = { id: number; name: string }
type Overview = {
  name?: string
  period?: string
  amount?: number
  level?: number
}
type Props = { session: Session; side: Side; onEnd: (expired: boolean) => void }

export function DemoAccount(props: Props) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { site, handle, username } = props.session
  const [busy, setBusy] = useState(false)
  const [pending, setPending] = useState<Key>()
  const form = useForm<{ name: string }>({ defaultValues: { name: '' } })
  const request = async <T,>(input: Parameters<typeof execute>[1]) => {
    try {
      return await execute<T>(props.side, { ...input, site, handle })
    } catch (error) {
      if (error instanceof CustomerExpired) props.onEnd(true)
      throw error
    }
  }
  const options = { gcTime: 0, retry: false, meta: { errorToast: false } }
  const scope = ['demo-account', props.side, site, handle]
  const overview = useQuery({
    ...options,
    queryKey: [...scope, 'overview'],
    queryFn: () => request<Overview>({ action: 'overview' }),
  })
  const models = useQuery({
    ...options,
    queryKey: [...scope, 'models'],
    queryFn: () => request<string[]>({ action: 'models' }),
  })
  const keys = useQuery({
    ...options,
    queryKey: [...scope, 'keys'],
    queryFn: () => request<{ items: Key[] }>({ action: 'keys' }),
  })
  const enterprise = props.side === 'enterprise'
  const refresh = () => {
    void overview.refetch()
    void models.refetch()
    void keys.refetch()
  }
  const write = async (input: Parameters<typeof execute>[1]) => {
    setBusy(true)
    try {
      await request(input)
      if (input.action === 'logout') {
        props.onEnd(false)
        return
      }
      form.reset()
      setPending(undefined)
      await keys.refetch()
    } catch (error) {
      handleServerError(error)
    } finally {
      setBusy(false)
    }
  }
  const create = form.handleSubmit(({ name }) =>
    write({
      action: 'create',
      body: { name: name.trim() },
    })
  )
  return (
    <div className='grid gap-4'>
      <div className='flex flex-wrap items-center gap-2 text-sm'>
        <Badge>{username}</Badge>
        {enterprise && (
          <span className='break-all'>
            {overview.data?.name} /{site}/
          </span>
        )}
        <Button variant='secondary' disabled={busy} onClick={refresh}>
          {t('Refresh')}
        </Button>
        <Button
          variant='outline'
          disabled={busy}
          onClick={() => void write({ action: 'logout' })}
        >
          {t('Sign out of demo')}
        </Button>
      </div>
      <div className='grid min-w-0 gap-4 lg:grid-cols-2'>
        <SettingsCard
          title={
            enterprise ? t('Organization overview') : t('Membership growth')
          }
        >
          {overview.isPending && <LoadingState inline />}
          {overview.error && <Failure error={overview.error} />}
          {overview.data &&
            (enterprise ? (
              <p>
                {overview.data.name} · {overview.data.period}
              </p>
            ) : (
              <p>
                {t('Growth amount')} ·{' '}
                {formatNumber(overview.data.amount ?? 0, locale)}
              </p>
            ))}
        </SettingsCard>
        <SettingsCard title={t('Available models')}>
          {models.isPending && <LoadingState inline />}
          {models.error && <Failure error={models.error} />}
          {models.data?.length === 0 && <EmptyState className='min-h-20' />}
          <div className='flex max-h-40 flex-wrap gap-1 overflow-auto'>
            {models.data?.map((model) => (
              <Badge variant='secondary' key={model}>
                {model}
              </Badge>
            ))}
          </div>
        </SettingsCard>
      </div>
      <SettingsCard
        title={t('API Keys')}
        description={t('Demo keys have zero quota and expire after one hour.')}
      >
        <form className='mb-3 flex flex-wrap items-end gap-2' onSubmit={create}>
          <div className='grid min-w-0 gap-2'>
            <Label htmlFor='demo-key'>{t('Test key name')}</Label>
            <Input
              required
              maxLength={12}
              id='demo-key'
              pattern='.*\S.*'
              {...form.register('name')}
            />
          </div>
          <Button type='submit' disabled={busy}>
            {t('Create test key')}
          </Button>
        </form>
        {keys.isPending && <LoadingState inline />}
        {keys.error && <Failure error={keys.error} />}
        {keys.data?.items.length === 0 && <EmptyState className='min-h-20' />}
        <ul className='divide-y'>
          {keys.data?.items.map((item) => (
            <li
              key={item.id}
              className='flex flex-wrap items-center justify-between gap-2 py-2'
            >
              <span className='break-all'>{item.name}</span>
              {item.name.startsWith('[Demo] ') && (
                <Button
                  variant='destructive'
                  size='sm'
                  disabled={busy}
                  onClick={() => setPending(item)}
                >
                  {t('Delete')}
                </Button>
              )}
            </li>
          ))}
        </ul>
        <ConfirmDialog
          open={!!pending}
          onOpenChange={(open) => {
            if (!open) setPending(undefined)
          }}
          title={t('Delete test key?')}
          desc={pending?.name ?? ''}
          destructive
          confirmText={t('Delete')}
          isLoading={busy}
          handleConfirm={() => {
            if (pending) void write({ action: 'delete', id: pending.id })
          }}
        />
      </SettingsCard>
    </div>
  )
}

function Failure(props: { error: unknown }) {
  return (
    <Alert variant='destructive'>
      <AlertDescription>{getServerErrorMessage(props.error)}</AlertDescription>
    </Alert>
  )
}
