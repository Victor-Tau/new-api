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
import { SlidersHorizontal } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { hasPermission } from '@/lib/admin-permissions'
import { useAuthStore } from '@/stores/auth-store'

import {
  accessOptions,
  changeAccess,
  getAccessDetail,
  getManagedKeys,
  type AccessChange,
  type AccessDetail,
  type AccessOptions,
} from '../api'
import type { User } from '../types'
import { QuotePreview } from './quote-preview'
import { useUsers } from './users-provider'

export function UserAccess(props: { users: User[]; compact?: boolean }) {
  const { t } = useTranslation()
  const { setAccessDialog } = useUsers()
  const title = t('Access and pricing')
  const users = props.users
  if (!users.length || users.some((u) => u.DeletedAt)) return null
  return (
    <Button
      type='button'
      variant={props.compact ? 'ghost' : 'outline'}
      size={props.compact ? 'icon-sm' : 'default'}
      aria-label={title}
      title={title}
      onClick={() => setAccessDialog(<AccessDialog users={users} />)}
    >
      <SlidersHorizontal />
      {!props.compact && title}
    </Button>
  )
}

function AccessDialog({ users }: { users: User[] }) {
  const { t } = useTranslation()
  const { setAccessDialog, verificationActive } = useUsers()
  return (
    <Dialog
      open={!verificationActive}
      onOpenChange={(open) => {
        if (!open && !verificationActive) setAccessDialog(null)
      }}
      title={t('Access and pricing')}
      description={
        users.length === 1
          ? `${users[0].username} · #${users[0].id}`
          : t('Selected users: {{count}}', { count: users.length })
      }
      contentClassName='sm:max-w-3xl rounded-2xl'
    >
      <AccessEditor users={users} key={users.map((u) => u.id).join(',')} />
    </Dialog>
  )
}

function AccessEditor({ users }: { users: User[] }) {
  const { t } = useTranslation()
  const viewer = useAuthStore((s) => s.auth.user)
  const accounts = hasPermission(viewer, 'retail', 'accounts')
  const billing = hasPermission(viewer, 'retail', 'billing_write')
  const { requestVerification, triggerRefresh } = useUsers()
  const client = useQueryClient()
  const id = users.length === 1 ? users[0].id : 0
  const [tab, setTab] = useState('settings')
  const detail = useQuery({
    queryKey: ['user-access', 'detail', id],
    queryFn: () => getAccessDetail(id, ''),
    enabled: !!id,
    gcTime: 0,
  })
  const keys = useQuery({
    queryKey: ['user-access', 'keys', id],
    queryFn: () => getManagedKeys(id),
    enabled: !!id && accounts && tab === 'keys',
    gcTime: 0,
  })
  const options = useQuery(accessOptions)
  const mutation = useMutation({
    retry: false,
    mutationFn: async (change: AccessChange) => {
      const proof = await requestVerification({
        scope: 'admin.user.access',
        context: change,
        title: t('Verify changes'),
        description: t(
          'Only the selected setting will change for {{count}} users.',
          { count: users.length }
        ),
      })
      if (!proof) return false
      await changeAccess(change, proof.proof_token)
      return true
    },
    onSuccess: async (saved) => {
      if (!saved) return
      toast.success(t('Changes saved'))
      triggerRefresh()
      await client.invalidateQueries({ queryKey: ['user-access'] })
    },
  })
  if (options.isError) {
    return <ErrorState onRetry={() => void options.refetch()} />
  }
  if (!options.data) return <LoadingState />
  const d = detail.data
  const o = options.data
  const actions: Record<string, string> = {}
  if (accounts) {
    Object.assign(actions, {
      grant: t('Grant access'),
      exclude: t('Exclude groups'),
      inherit: t('Restore inheritance'),
      defaults: t('Accept default groups'),
      clear: t('Clear all access'),
    })
  }
  if (billing) {
    Object.assign(actions, {
      price: t('Change price group'),
      discount_add: t('Add manual discounts'),
      discount_remove: t('Remove manual discounts'),
      order: t('Discount order'),
    })
  }
  const change = (action: string, values: string[], token_id?: number) => {
    const version = [
      'price',
      'discount_add',
      'discount_remove',
      'order',
    ].includes(action)
      ? o.version
      : undefined
    mutation.mutate({
      ids: users.map((u) => u.id),
      action,
      values,
      token_id,
      version,
    })
  }
  return (
    <Tabs value={tab} onValueChange={setTab} className='gap-4'>
      {id > 0 && (
        <TabsList className='h-auto w-full rounded-xl [&_button]:min-h-10 [&_button]:px-1 [&_button]:text-xs sm:[&_button]:text-sm'>
          <TabsTrigger value='settings'>{t('Settings')}</TabsTrigger>
          <TabsTrigger value='quote'>{t('Quote preview')}</TabsTrigger>
          {accounts && <TabsTrigger value='keys'>{t('API Keys')}</TabsTrigger>}
        </TabsList>
      )}
      <TabsContent value='settings' className='grid gap-4'>
        {id > 0 && detail.isPending && <LoadingState />}
        {detail.isError && <ErrorState onRetry={() => void detail.refetch()} />}
        {d && <CurrentAccess options={o} detail={d} />}
        {Object.keys(actions).length > 0 && (
          <ChangeForm
            key={o.version}
            actions={actions}
            options={o}
            detail={d}
            disabled={mutation.isPending || (id > 0 && !d)}
            change={change}
          />
        )}
      </TabsContent>
      <TabsContent value='quote'>
        {id > 0 && tab === 'quote' && <QuotePreview id={id} />}
      </TabsContent>
      <TabsContent value='keys'>
        {keys.isPending && <LoadingState />}
        {keys.isError && <ErrorState onRetry={() => void keys.refetch()} />}
        {keys.data?.length === 0 && <p>{t('No API keys')}</p>}
        {keys.data?.map((key) => (
          <div
            key={key.id}
            className='flex items-center justify-between gap-4 border-b py-3'
          >
            <div className='min-w-0 break-all'>
              {key.name} · #{key.id}
              <div className='text-muted-foreground text-xs'>
                {key.status === 1 ? t('Enabled') : t('Disabled')}
              </div>
            </div>
            <Button
              type='button'
              variant='outline'
              disabled={mutation.isPending || ![1, 2].includes(key.status)}
              onClick={() =>
                change(
                  key.status === 1 ? 'key_disable' : 'key_enable',
                  [],
                  key.id
                )
              }
            >
              {key.status === 1 ? t('Disable') : t('Enable')}
            </Button>
          </div>
        ))}
      </TabsContent>
    </Tabs>
  )
}

function CurrentAccess({
  options,
  detail: d,
}: {
  options: AccessOptions
  detail: AccessDetail
}) {
  const { t } = useTranslation()
  const source = (code: string) => {
    if (d.grants?.includes(code)) return t('Individually granted')
    if (d.preferences.excluded?.includes(code)) return t('Excluded')
    if (d.effective_groups[code]) return t('Open by default')
    return t('No access')
  }
  const discounts = d.active_discounts.map((name) => {
    const kind = options.discounts.find((r) => r.name === name)?.source
    if (kind === 'student') return `${name} · ${t('Student discount')}`
    return kind === 'VIP' ? `${name} · ${t('Automatic')}` : name
  })
  return (
    <div className='grid gap-3 text-sm'>
      {d.review && (
        <p role='status' className='rounded-xl border p-3'>
          {t(
            'Review the previous empty assignment before accepting default groups.'
          )}
        </p>
      )}
      <dl className='bg-muted/50 divide-y rounded-xl px-4'>
        {[
          [t('Price group'), d.price_group],
          [t('Active discounts'), discounts.join(' → ') || '—'],
        ].map(([k, v]) => (
          <div key={k} className='flex justify-between gap-4 py-3'>
            <dt>{k}</dt>
            <dd className='min-w-0 text-right break-words'>{v}</dd>
          </div>
        ))}
      </dl>
      <h3 className='font-medium'>{t('Permission groups')}</h3>
      <dl className='divide-y rounded-xl border px-4'>
        {options.groups.map((g) => (
          <div
            className='flex items-center justify-between gap-3 py-3'
            key={g.code}
          >
            <dt className='min-w-0 break-words'>
              {g.name} <span className='text-muted-foreground'>{g.code}</span>
            </dt>
            <dd>{source(g.code)}</dd>
          </div>
        ))}
        {Object.keys(d.effective_groups)
          .filter((code) => !options.groups.some((g) => g.code === code))
          .map((code) => (
            <div key={code} className='flex justify-between py-3'>
              <dt>{code}</dt>
              <dd>{t('Legacy access')}</dd>
            </div>
          ))}
        {Object.keys(d.effective_groups).length === 0 && (
          <div className='text-muted-foreground py-3'>{t('No access')}</div>
        )}
      </dl>
    </div>
  )
}

function ChangeForm(props: {
  actions: Record<string, string>
  options: AccessOptions
  detail?: AccessDetail
  disabled: boolean
  change: (action: string, values: string[]) => void
}) {
  const { t } = useTranslation()
  const [action, setAction] = useState('')
  const [values, select] = useState<string[]>([])
  const { options: o } = props
  const choices = action.startsWith('discount')
    ? o.discounts
        .filter((d) => d.source === 'manual')
        .map((d) => ({ value: d.name, label: d.name }))
    : o.groups.map((g) => ({ value: g.code, label: `${g.name} · ${g.code}` }))
  const noValues = ['clear', 'defaults'].includes(action)
  const order = action === 'order'
  const sorted = [
    ...values,
    ...o.discounts.map((d) => d.name).filter((name) => !values.includes(name)),
  ]
  return (
    <fieldset
      disabled={props.disabled}
      className='bg-muted/50 grid gap-3 rounded-xl p-4'
    >
      <Label>{t('Change one setting')}</Label>
      <NativeSelect
        className='w-full'
        aria-label={t('Change one setting')}
        value={action}
        onChange={(e) => {
          setAction(e.target.value)
          select(e.target.value === 'order' ? (props.detail?.order ?? []) : [])
        }}
      >
        <NativeSelectOption value=''>
          {t('Select an action')}
        </NativeSelectOption>
        {Object.entries(props.actions).map(([k, v]) => (
          <NativeSelectOption key={k} value={k}>
            {v}
          </NativeSelectOption>
        ))}
      </NativeSelect>
      {action === 'price' && (
        <NativeSelect
          className='w-full'
          aria-label={t('Price group')}
          value={values[0] ?? ''}
          onChange={(e) => select([e.target.value])}
        >
          <NativeSelectOption value='' disabled>
            {t('Select a price group')}
          </NativeSelectOption>
          {o.prices.map((name) => (
            <NativeSelectOption key={name} value={name}>
              {name}
            </NativeSelectOption>
          ))}
        </NativeSelect>
      )}
      {order && (
        <>
          <p className='text-muted-foreground text-xs'>
            {t('Only eligible discounts apply, from top to bottom.')}
          </p>
          {sorted.map((name, i) => (
            <div key={name} className='flex items-center justify-between gap-2'>
              <span>{name}</span>
              <Button
                type='button'
                size='sm'
                variant='outline'
                disabled={!i}
                onClick={() => {
                  const next = [...sorted]
                  next.splice(i - 1, 0, ...next.splice(i, 1))
                  select(next)
                }}
              >
                {t('Move up')}
              </Button>
            </div>
          ))}
          <Button type='button' variant='outline' onClick={() => select([])}>
            {t('Reset order')}
          </Button>
        </>
      )}
      {action && !order && !noValues && action !== 'price' && (
        <MultiSelect
          options={choices}
          allowCreate={false}
          selected={values}
          onChange={select}
        />
      )}
      {action && (
        <Button
          type='button'
          variant={action === 'clear' ? 'destructive' : 'default'}
          disabled={props.disabled || (!noValues && !order && !values.length)}
          onClick={() => props.change(action, values)}
        >
          {props.actions[action]}
        </Button>
      )}
    </fieldset>
  )
}
