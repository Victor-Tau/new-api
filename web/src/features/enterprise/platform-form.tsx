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
import { useQueryClient } from '@tanstack/react-query'
import type { ComponentProps, ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { hasPermission } from '@/lib/admin-permissions'
import { formatNumber } from '@/lib/format'
import { siteKey } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

import { useOrganizationAmounts } from './lib/organization'
import { isQuota } from './lib/platform'

export function usePlatform() {
  const user = useAuthStore((s) => s.auth.user)
  const client = useQueryClient()
  const { t } = useTranslation()
  return {
    can: (action: string) => hasPermission(user, 'organization', action),
    channels: hasPermission(user, 'channel', 'read'),
    manageChannels: hasPermission(user, 'channel', 'sensitive_write'),
    key: ['enterprise', siteKey('platform'), user?.id],
    saved: () => {
      toast.success(t('Changes saved'))
      void client.invalidateQueries({ queryKey: ['enterprise'] })
    },
  }
}

export function PlatformField(props: {
  name: string
  label: string
  hint?: ReactNode
  input?: ComponentProps<typeof Input>
  options?: [string, string][]
  multiline?: boolean
}) {
  return (
    <FormField
      name={props.name}
      render={({ field }) => {
        let control = <Input {...field} {...props.input} />
        if (props.multiline) control = <Textarea rows={3} {...field} />
        if (props.options)
          control = (
            <NativeSelect className='w-full' {...field}>
              {props.options.map(([value, label]) => (
                <NativeSelectOption key={value} value={value}>
                  {label}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )
        return (
          <FormItem className='min-w-0'>
            <FormLabel className='break-all'>{props.label}</FormLabel>
            <FormControl>{control}</FormControl>
            {props.hint && <FormDescription>{props.hint}</FormDescription>}
            <FormMessage />
          </FormItem>
        )
      }}
    />
  )
}

export function Amount(props: { value: number }) {
  const { t } = useTranslation()
  const { locale, quota } = useOrganizationAmounts()
  return (
    <span className='tabular-nums'>
      {quota(props.value)} ·{' '}
      {t('{{amount}} quota units', {
        amount: formatNumber(props.value, locale),
      })}
    </span>
  )
}

export function AmountField(props: {
  name: string
  label: string
  value: string
}) {
  return (
    <PlatformField
      name={props.name}
      label={props.label}
      input={{ inputMode: 'numeric' }}
      hint={
        isQuota(props.value) ? (
          <Amount value={Number(props.value)} />
        ) : undefined
      }
    />
  )
}

export function ReasonField() {
  const { t } = useTranslation()
  return (
    <PlatformField
      name='reason'
      label={t('Reason')}
      input={{ maxLength: 512, autoComplete: 'off' }}
    />
  )
}

export function WriteDialog(props: {
  title: string
  description?: string
  submit: string
  pending: boolean
  close: () => void
  onSubmit: ComponentProps<'form'>['onSubmit']
  children: ReactNode
  destructive?: boolean
}) {
  const { t } = useTranslation()
  return (
    <Dialog
      open
      title={props.title}
      description={props.description}
      onOpenChange={(open) => {
        if (!open && !props.pending) props.close()
      }}
    >
      <form noValidate onSubmit={props.onSubmit}>
        <fieldset className='grid min-w-0 gap-4' disabled={props.pending}>
          {props.children}
          <ReasonField />
          <div className='flex flex-wrap justify-end gap-2'>
            <Button type='button' variant='outline' onClick={props.close}>
              {t('Cancel')}
            </Button>
            <Button
              type='submit'
              disabled={props.pending}
              variant={props.destructive ? 'destructive' : 'default'}
            >
              {props.submit}
            </Button>
          </div>
        </fieldset>
      </form>
    </Dialog>
  )
}
