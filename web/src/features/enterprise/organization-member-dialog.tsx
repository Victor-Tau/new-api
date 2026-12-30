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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { MultiSelect } from '@/components/multi-select'
import { Button } from '@/components/ui/button'
import {
  Field,
  FieldDescription,
  FieldError,
  FieldLabel,
} from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'

import { useEnterpriseWrite } from './api'
import {
  memberChange,
  memberSchema,
  type MemberForm,
  type MemberGroup,
  type MemberTarget,
  organizationBase,
  useOrganizationData,
} from './lib/organization'
import { OrganizationData, QuotaField } from './organization-ui'

type MemberDialogProps = {
  target: MemberTarget
  organizationID: number
  onClose: () => void
  onSaved: (activation?: string, multiple?: boolean) => void
}

function GrantFields(props: { form: ReturnType<typeof useForm<MemberForm>> }) {
  const { t } = useTranslation()
  const groups = useOrganizationData<MemberGroup[]>(
    `${organizationBase}/members/groups`
  )
  const form = props.form
  return (
    <>
      <Field>
        <FieldLabel htmlFor='limit-type'>{t('Limit period')}</FieldLabel>
        <NativeSelect
          id='limit-type'
          className='w-full'
          {...form.register('limit_type', {
            onChange: (e) => {
              if (e.target.value === 'unlimited') {
                form.setValue('limit', '0', { shouldValidate: true })
              }
            },
          })}
        >
          <NativeSelectOption value='monthly'>
            {t('Monthly')}
          </NativeSelectOption>
          <NativeSelectOption value='cumulative'>
            {t('Cumulative')}
          </NativeSelectOption>
          <NativeSelectOption value='unlimited'>
            {t('Unlimited')}
          </NativeSelectOption>
        </NativeSelect>
      </Field>
      {form.watch('limit_type') !== 'unlimited' && (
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
      <OrganizationData query={groups}>
        {(options) => (
          <Field>
            <FieldLabel htmlFor='member-groups'>{t('Model groups')}</FieldLabel>
            <Controller
              control={form.control}
              name='groups'
              render={({ field }) => (
                <MultiSelect
                  id='member-groups'
                  options={options.map((group) => ({
                    value: String(group.id),
                    label: `${group.name} (${group.code})`,
                  }))}
                  selected={field.value}
                  onChange={field.onChange}
                  placeholder={t('No model groups selected')}
                />
              )}
            />
            <FieldDescription>
              {t('A zero limit or no assigned groups blocks model requests.')}
            </FieldDescription>
          </Field>
        )}
      </OrganizationData>
    </>
  )
}

export function MemberDialog(props: MemberDialogProps) {
  const { t } = useTranslation()
  const { member, action } = props.target
  const creating = action === 'create_member'
  const write = useEnterpriseWrite()
  const form = useForm<MemberForm>({
    resolver: zodResolver(memberSchema(t, action)),
    defaultValues: {
      username: '',
      display_name: '',
      email: '',
      reason: '',
      mode: 'single',
      limit_type: member?.limit_type ?? 'monthly',
      limit: String(member?.limit_quota ?? 0),
      groups: member?.group_ids.map(String) ?? [],
    },
  })
  const mutation = useMutation({
    gcTime: 0,
    retry: false,
    mutationFn: async (values: MemberForm) => {
      const enrollment =
        action === 'set_registration' || action === 'issue_code'
      const memberPath = member ? `/${member.id}` : ''
      const path = `${organizationBase}/members${
        enrollment ? '/enrollment' : memberPath
      }`
      const result = await write<{ activation_token?: string }>(
        creating || enrollment ? 'post' : 'patch',
        path,
        memberChange(props.target, values),
        {
          action,
          organizationID: props.organizationID,
          targetID: member?.id ?? 0,
        }
      )
      // Do not put activation codes into the mutation cache.
      props.onSaved(result?.activation_token, values.mode === 'multiple')
    },
  })
  const submit = form.handleSubmit((values) => mutation.mutate(values))
  const onOpenChange = (open: boolean) => {
    if (!open && !mutation.isPending) props.onClose()
  }
  const reason = (
    <Field data-invalid={!!form.formState.errors.reason}>
      <FieldLabel htmlFor='member-reason'>{t('Reason')}</FieldLabel>
      <Input
        id='member-reason'
        maxLength={512}
        autoComplete='off'
        {...form.register('reason')}
        aria-invalid={!!form.formState.errors.reason}
      />
      <FieldError>{form.formState.errors.reason?.message}</FieldError>
      {mutation.isError && (
        <FieldError>
          {t('The change could not be saved. Check the details and try again.')}
        </FieldError>
      )}
    </Field>
  )
  if (action !== 'update_member' && !creating) {
    const actions = {
      set_registration: [
        props.target.enabled
          ? t('Enable self-registration')
          : t('Disable self-registration'),
        props.target.enabled
          ? t(
              'Anyone with this site address can create an account. New members have no model groups and a zero limit.'
            )
          : t(
              'New members will need an activation code. Existing accounts will keep working.'
            ),
      ],
      issue_code: [
        t('Create activation code'),
        t(
          'Each recipient chooses a new username. New members have no model groups and a zero limit. Codes expire in 15 minutes.'
        ),
      ],
      disable_key: [
        t('Disable key'),
        t('Key #{{id}} will stop working permanently.', {
          id: props.target.keyID,
        }),
      ],
      restore_member: [
        t('Restore member'),
        t('Previously disabled keys will stay disabled.'),
      ],
      disable_member: [
        t('Disable member'),
        t('This signs the member out and disables all their keys.'),
      ],
      resend_activation: [
        t('New activation code'),
        t('The previous activation code will stop working.'),
      ],
    }
    const [title, description] = actions[action]
    return (
      <ConfirmDialog
        open
        onOpenChange={onOpenChange}
        title={title}
        desc={
          <p>
            {member && `${member.username} · `}
            {description}
          </p>
        }
        isLoading={mutation.isPending}
        destructive={action === 'disable_key' || action === 'disable_member'}
        handleConfirm={() => void submit()}
      >
        {action === 'issue_code' && (
          <Field>
            <FieldLabel htmlFor='activation-mode'>{t('Code usage')}</FieldLabel>
            <NativeSelect
              id='activation-mode'
              className='w-full'
              {...form.register('mode')}
            >
              <NativeSelectOption value='single'>
                {t('Single use')}
              </NativeSelectOption>
              <NativeSelectOption value='multiple'>
                {t('Multiple uses')}
              </NativeSelectOption>
            </NativeSelect>
          </Field>
        )}
        {reason}
      </ConfirmDialog>
    )
  }

  const fields = {
    username: t('Username'),
    display_name: t('Display name'),
    email: t('Email'),
  }
  return (
    <Dialog
      open
      title={creating ? t('Add member') : t('Edit member')}
      description={member?.username}
      onOpenChange={onOpenChange}
      footer={
        <>
          <Button
            variant='outline'
            onClick={props.onClose}
            disabled={mutation.isPending}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='submit'
            form='member-change'
            disabled={mutation.isPending}
          >
            {t('Save')}
          </Button>
        </>
      }
    >
      <form
        id='member-change'
        className='flex flex-col gap-4'
        onSubmit={submit}
        noValidate
      >
        {creating &&
          (Object.keys(fields) as (keyof typeof fields)[]).map((name) => {
            const error = form.formState.errors[name]
            return (
              <Field key={name} data-invalid={!!error}>
                <FieldLabel htmlFor={`member-${name}`}>
                  {fields[name]}
                </FieldLabel>
                <Input
                  id={`member-${name}`}
                  {...form.register(name)}
                  autoComplete='off'
                  aria-invalid={!!error}
                />
                <FieldError>{error?.message}</FieldError>
              </Field>
            )
          })}
        <GrantFields form={form} />
        {reason}
      </form>
    </Dialog>
  )
}
