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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation } from '@tanstack/react-query'
import { Controller, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { DateTimePicker } from '@/components/datetime-picker'
import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { AutoGroupOrderEditor } from '@/features/keys/components/auto-group-order-editor'
import type { ApiKey, TokenAutoGroupsConfig } from '@/features/keys/types'

import { useEnterpriseWrite } from './api'
import { keySchema, type KeyForm } from './lib/organization'
import { QuotaField } from './organization-ui'

export type OrganizationKey = ApiKey & {
  user_id: number
  available_quota?: number
  reserved_quota: number
  limit_quota?: number
}

function payload(values: KeyForm, current?: OrganizationKey) {
  const auto = values.group === 'auto'
  const inherit = auto && values.auto === 'inherit'
  return {
    id: current?.id,
    name: values.name,
    group: values.group,
    cross_group_retry: auto && values.retry,
    ...(auto && !inherit && { auto_groups: values.order }),
    ...(inherit &&
      !!current?.auto_groups?.length && { inherit_auto_groups: true }),
    unlimited_quota: values.unlimited,
    ...(!values.unlimited && { limit_quota: Number(values.limit) }),
    expired_time: values.expires
      ? Math.floor(values.expires.getTime() / 1000)
      : -1,
    // Preserve restrictions the organization editor does not change.
    model_limits_enabled: current?.model_limits_enabled ?? false,
    model_limits: current?.model_limits ?? '',
    allow_ips: current?.allow_ips ?? '',
  }
}

export function OrganizationKeyDialog(props: {
  token?: OrganizationKey
  groups: TokenAutoGroupsConfig
  onClose: () => void
  onSaved: () => void
}) {
  const { t } = useTranslation()
  const current = props.token
  const write = useEnterpriseWrite()
  const options = props.groups.groups.map((value) => ({ value, label: value }))
  const form = useForm<KeyForm>({
    resolver: zodResolver(
      keySchema(t, props.groups.groups, props.groups.max_count)
    ),
    defaultValues: {
      name: current?.name ?? '',
      group: current?.group ?? '',
      order: current?.auto_groups ?? [],
      auto: current?.auto_groups?.length ? 'custom' : 'inherit',
      retry: current?.cross_group_retry ?? false,
      limit: String(current?.limit_quota ?? 0),
      unlimited: current?.unlimited_quota ?? false,
      expires:
        current && current.expired_time > 0
          ? new Date(current.expired_time * 1000)
          : null,
    },
  })
  const mutation = useMutation({
    mutationFn: (values: KeyForm) =>
      write(current ? 'put' : 'post', '/api/token/', payload(values, current)),
    onSuccess: props.onSaved,
    retry: false,
    gcTime: 0,
  })
  const errors = form.formState.errors
  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !mutation.isPending) props.onClose()
      }}
      title={current ? t('Edit API key') : t('Create API key')}
      footer={
        <>
          <Button
            variant='outline'
            disabled={mutation.isPending}
            onClick={props.onClose}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form='organization-key'
            disabled={mutation.isPending}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      <form
        id='organization-key'
        className='flex flex-col gap-4'
        noValidate
        onSubmit={form.handleSubmit((values) => mutation.mutate(values))}
      >
        <Field data-invalid={!!errors.name}>
          <FieldLabel htmlFor='org-key-name'>{t('Key name')}</FieldLabel>
          <Input
            id='org-key-name'
            autoComplete='off'
            aria-invalid={!!errors.name}
            {...form.register('name')}
          />
          <FieldError>{errors.name?.message}</FieldError>
        </Field>
        <Field data-invalid={!!errors.group}>
          <FieldLabel htmlFor='org-key-group'>{t('Model group')}</FieldLabel>
          <NativeSelect
            id='org-key-group'
            className='w-full'
            aria-invalid={!!errors.group}
            {...form.register('group')}
          >
            <NativeSelectOption value='' disabled>
              {t('Select a group')}
            </NativeSelectOption>
            <NativeSelectOption value='auto'>{t('Auto')}</NativeSelectOption>
            {options.map((g) => (
              <NativeSelectOption key={g.value} value={g.value}>
                {g.label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <FieldError>{errors.group?.message}</FieldError>
        </Field>
        {form.watch('group') === 'auto' && (
          <>
            <Field>
              <FieldDescription>
                {t(
                  'Auto follows your authorized contract groups unless you set a custom order.'
                )}
              </FieldDescription>
              <AutoGroupOrderEditor
                options={options}
                globalOptions={options}
                maxCount={props.groups.max_count}
                mode={form.watch('auto')}
                value={form.watch('order')}
                aria-invalid={!!errors.order}
                onChange={(selection) => {
                  form.setValue('auto', selection.mode)
                  form.setValue('order', selection.groups, {
                    shouldValidate: true,
                  })
                }}
              />
              <FieldError>{errors.order?.message}</FieldError>
            </Field>
            <Field orientation='horizontal'>
              <Checkbox
                id='org-key-retry'
                checked={form.watch('retry')}
                onCheckedChange={(v) => form.setValue('retry', v)}
              />
              <FieldLabel htmlFor='org-key-retry'>
                {t('Allow cross-group retries')}
              </FieldLabel>
            </Field>
          </>
        )}
        <Field orientation='horizontal'>
          <Checkbox
            id='org-key-unlimited'
            checked={form.watch('unlimited')}
            disabled={
              !!current &&
              (current.used_quota > 0 || current.reserved_quota > 0)
            }
            onCheckedChange={(v) => {
              form.setValue('unlimited', v)
              if (v) form.setValue('limit', '0', { shouldValidate: true })
            }}
          />
          <FieldLabel htmlFor='org-key-unlimited'>
            {t('Unlimited key quota')}
          </FieldLabel>
        </Field>
        {!form.watch('unlimited') && (
          <Controller
            control={form.control}
            name='limit'
            render={({ field, fieldState }) => (
              <QuotaField
                value={field.value}
                onChange={field.onChange}
                error={fieldState.error?.message}
              />
            )}
          />
        )}
        <Controller
          control={form.control}
          name='expires'
          render={({ field, fieldState }) => (
            <Field aria-label={t('Expiration')}>
              <span>{t('Expiration')}</span>
              <DateTimePicker
                value={field.value ?? undefined}
                onChange={(date) => field.onChange(date ?? null)}
                placeholder={t('Never expires')}
              />
              <FieldError>{fieldState.error?.message}</FieldError>
            </Field>
          )}
        />
        {mutation.isError && (
          <FieldError>
            {t(
              'The change could not be saved. Check the details and try again.'
            )}
          </FieldError>
        )}
      </form>
    </Dialog>
  )
}
