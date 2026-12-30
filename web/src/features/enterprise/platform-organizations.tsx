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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { isAxiosError } from 'axios'
import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table'
import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { MultiSelect } from '@/components/multi-select'
import { PasswordInput } from '@/components/password-input'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { encryptPassword } from '@/features/auth/lib/password-encryption'
import {
  handleServerError,
  markServerErrorHandled,
} from '@/lib/handle-server-error'
import { getServerErrorMessage } from '@/lib/server-error-message'
import { splitPlatform } from '@/lib/site'
import { statusQueryOptions } from '@/lib/status-query'

import { getEnterprise, useEnterpriseWrite } from './api'
import type { Versions } from './lib/contract'
import {
  adminSchema,
  generateInitialPassword,
  modelGroupsPath,
  type ModelGroup,
  grantsSchema,
  organizationsPath,
  reasonField,
  siteSegment,
  splitList,
  type Organization,
} from './lib/platform'
import {
  AmountField,
  PlatformField,
  ReasonField,
  usePlatform,
  WriteDialog,
} from './platform-form'

type Selection =
  | { action: 'create' }
  | {
      action: 'credentials'
      org: Organization
      username: string
      password: string
    }
  | {
      action: 'replace_admin' | 'addresses' | 'status' | 'admin_grants'
      org: Organization
    }

export function Organizations(props: { rows: Organization[] }) {
  const { t } = useTranslation()
  const { can } = usePlatform()
  const [selection, setSelection] = useState<Selection>()
  const close = () => setSelection(undefined)

  return (
    <div className='grid min-w-0 gap-4'>
      {can('write') && (
        <Button
          className='justify-self-start'
          onClick={() => setSelection({ action: 'create' })}
        >
          {t('Create organization')}
        </Button>
      )}
      <StaticDataTable
        data={props.rows}
        getRowKey={(row) => row.id}
        emptyContent={<EmptyState title={t('No organizations on this page')} />}
        columns={[
          {
            id: 'name',
            header: t('Organization'),
            cell: (org) => (
              <div className='grid gap-1'>
                <strong>{org.name}</strong>
                <code className='text-muted-foreground'>/{org.path_key}/</code>
              </div>
            ),
          },
          {
            id: 'status',
            header: t('Status'),
            cell: (org) =>
              org.status === 'active' ? (
                <Badge variant='secondary'>{t('Active')}</Badge>
              ) : (
                <Badge variant='warning'>{t('Suspended')}</Badge>
              ),
          },
          {
            id: 'admin',
            header: t('Administrator ID'),
            cell: (org) => org.admin_member_id,
          },
          {
            id: 'actions',
            header: t('Actions'),
            cell: (org) => (
              <div className='flex flex-wrap gap-2'>
                <Button
                  size='sm'
                  variant='outline'
                  onClick={() => setSelection({ org, action: 'addresses' })}
                >
                  {t('Site addresses')}
                </Button>
                {can('write') && (
                  <>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setSelection({ org, action: 'admin_grants' })
                      }
                    >
                      {t('Administrator access')}
                    </Button>
                    <Button
                      size='sm'
                      variant='outline'
                      onClick={() =>
                        setSelection({ org, action: 'replace_admin' })
                      }
                    >
                      {t('Replace administrator')}
                    </Button>
                    <Button
                      size='sm'
                      variant={
                        org.status === 'active' ? 'destructive' : 'outline'
                      }
                      onClick={() => setSelection({ org, action: 'status' })}
                    >
                      {org.status === 'active'
                        ? t('Suspend service')
                        : t('Resume service')}
                    </Button>
                  </>
                )}
              </div>
            ),
          },
        ]}
      />
      {selection?.action === 'addresses' && (
        <Dialog
          open
          title={selection.org.name}
          onOpenChange={(open) => {
            if (!open) close()
          }}
        >
          <Addresses org={selection.org} />
        </Dialog>
      )}
      {can('write') && (
        <>
          {(selection?.action === 'create' ||
            selection?.action === 'replace_admin') && (
            <AdministratorForm
              org={'org' in selection ? selection.org : undefined}
              close={close}
              onCreated={(org, username, password) =>
                setSelection({ action: 'credentials', org, username, password })
              }
            />
          )}
          {selection?.action === 'status' && (
            <ServiceStatus org={selection.org} close={close} />
          )}
          {selection?.action === 'admin_grants' && (
            <AdministratorAccess org={selection.org} close={close} />
          )}
          {selection?.action === 'credentials' && (
            <Dialog
              open
              title={t('Administrator sign-in details')}
              description={t(
                'Share these details privately. The initial password is shown only here, expires in 24 hours and must be changed at first sign-in.'
              )}
              onOpenChange={(open) => {
                if (!open) close()
              }}
            >
              <Addresses org={selection.org} credentials={selection} />
            </Dialog>
          )}
        </>
      )}
    </div>
  )
}

function Addresses(props: {
  org: Pick<Organization, 'login_url' | 'base_url' | 'root_url'>
  credentials?: { username: string; password: string }
}) {
  const { t } = useTranslation()
  const links = [[t('Login URL'), props.org.login_url, t('Copy login URL')]]
  if (props.credentials) {
    links.push([
      t('Administrator username'),
      props.credentials.username,
      t('Copy username'),
    ])
  } else {
    links.push(
      [t('Site root URL'), props.org.root_url, t('Copy site root URL')],
      [t('OpenAI Base URL'), props.org.base_url, t('Copy OpenAI Base URL')]
    )
  }
  return (
    <dl className='grid gap-2 rounded-lg border p-3'>
      {links.map(([label, url, copy]) => (
        <div key={label} className='grid gap-1'>
          <dt className='text-muted-foreground text-xs'>{label}</dt>
          <dd className='flex items-center justify-between gap-2'>
            <code className='break-all'>{url}</code>
            <CopyButton value={url} aria-label={copy} />
          </dd>
        </div>
      ))}
      {props.credentials && (
        <div className='grid gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Initial password')}
          </dt>
          <dd className='flex min-w-0 items-center gap-2'>
            <PasswordInput
              readOnly
              autoComplete='off'
              className='min-w-0 flex-1'
              aria-label={t('Initial password')}
              value={props.credentials.password}
            />
            <CopyButton
              value={props.credentials.password}
              aria-label={t('Copy initial password')}
            />
          </dd>
        </div>
      )}
    </dl>
  )
}

function Limits(props: { type: string; quota: string }) {
  const { t } = useTranslation()
  return (
    <div className='grid items-start gap-4 sm:grid-cols-2'>
      <PlatformField
        name='limit_type'
        label={t('Limit period')}
        options={[
          ['monthly', t('Monthly')],
          ['cumulative', t('Cumulative')],
          ['unlimited', t('Unlimited')],
        ]}
      />
      {props.type !== 'unlimited' && (
        <AmountField
          name='limit_quota'
          label={t('Administrator limit in quota units')}
          value={props.quota}
        />
      )}
    </div>
  )
}

function AdministratorForm(props: {
  org?: Organization
  close: () => void
  onCreated: (org: Organization, username: string, password: string) => void
}) {
  const { t } = useTranslation()
  const { saved } = usePlatform()
  const client = useQueryClient()
  const write = useEnterpriseWrite()
  const schema = adminSchema(!props.org)
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      username: '',
      password: '',
      display_name: '',
      email: '',
      name: '',
      path_key: '',
      limit_quota: '0',
      limit_type: 'monthly',
      reason: '',
    },
  })
  const [path, type, quota] = useWatch({
    control: form.control,
    name: ['path_key', 'limit_type', 'limit_quota'],
  })
  const key = siteSegment(path)
  const root = `${window.location.origin}/${encodeURIComponent(key)}/`
  const title = props.org
    ? t('Replace administrator')
    : t('Create organization')
  function generatePassword() {
    try {
      form.setValue('password', generateInitialPassword(), {
        shouldDirty: true,
        shouldValidate: true,
      })
    } catch {
      form.setError('password', {
        message: t(
          'Secure password generation is unavailable. Enter a password manually.'
        ),
      })
    }
  }

  const submit = useMutation({
    retry: false,
    gcTime: 0,
    networkMode: 'always',
    meta: { errorToast: false },
    mutationFn: async (values: Omit<z.infer<typeof schema>, 'password'>) => {
      // Neither mutation variables nor Axios errors may retain the password.
      const password = form.getValues('password')
      try {
        const status = await client.fetchQuery(statusQueryOptions)
        const encrypted = status?.password_login_encryption_enabled
        if (typeof encrypted !== 'boolean') {
          throw new Error(t('Invalid server response'))
        }
        const credentials = encrypted
          ? await encryptPassword(password)
          : { password }
        const admin = {
          ...credentials,
          username: values.username,
          email: values.email,
          display_name: values.display_name,
          limit_type: values.limit_type,
          limit_quota:
            values.limit_type === 'unlimited' ? 0 : Number(values.limit_quota),
        }
        const command = { admin, reason: values.reason }
        const result = props.org
          ? await write<Organization>(
              'patch',
              `${organizationsPath}/${props.org.id}`,
              { ...command, action: 'replace_admin' },
              { action: 'replace_admin', organizationID: props.org.id }
            )
          : await write<Organization>(
              'post',
              organizationsPath,
              {
                ...command,
                action: 'create',
                name: values.name,
                path_key: siteSegment(values.path_key),
              },
              { action: 'create', organizationID: 0 }
            )
        props.onCreated(result, values.username, password)
      } catch (error) {
        handleFailure(error, values.email)
        throw new Error(
          t('The change could not be saved. Check the details and try again.')
        )
      }
    },
    onSuccess: saved,
  })

  function handleFailure(error: unknown, email: string) {
    const response = isAxiosError<{ code?: string }>(error)
      ? error.response
      : undefined
    const code = response?.status === 409 ? response.data?.code : undefined
    if (
      response?.status === 400 &&
      response.data?.code === 'ORGANIZATION_INITIAL_PASSWORD_INVALID'
    ) {
      form.setError('password', {
        type: 'server',
        message: getServerErrorMessage(error),
      })
    } else if (code === 'ORGANIZATION_SITE_PATH_CONFLICT' && !props.org) {
      form.setError('path_key', {
        type: 'server',
        message: getServerErrorMessage(error),
      })
    } else if (code === 'ORGANIZATION_IDENTITY_CONFLICT') {
      if (email) {
        form.setError('root.identity', {
          type: 'server',
          message: getServerErrorMessage(error),
        })
      } else {
        form.setError('username', {
          type: 'server',
          message: t(
            'This username is already in use. Choose a different username.'
          ),
        })
      }
    } else {
      handleServerError(error)
      return
    }
    markServerErrorHandled(error)
  }
  return (
    <Form {...form}>
      <WriteDialog
        title={title}
        submit={title}
        pending={submit.isPending}
        close={props.close}
        destructive={!!props.org}
        description={
          props.org
            ? t(
                'Replacing the administrator of {{name}} immediately disables the previous account.',
                { name: props.org.name }
              )
            : undefined
        }
        onSubmit={form.handleSubmit(({ password: _password, ...values }) =>
          submit.mutate(values)
        )}
      >
        {!props.org && (
          <>
            <PlatformField name='name' label={t('Organization name')} />
            <PlatformField
              name='path_key'
              label={t('Site path')}
              input={{ autoCapitalize: 'none', spellCheck: false }}
              hint={t(
                'Use 1–32 Chinese characters, letters, digits or internal hyphens. The site path cannot be changed.'
              )}
            />
            {key && !splitPlatform && (
              <Addresses
                org={{
                  login_url: `${root}sign-in`,
                  root_url: root,
                  base_url: `${root}v1`,
                }}
              />
            )}
          </>
        )}
        <PlatformField
          name='username'
          label={t('Administrator username')}
          input={{
            autoComplete: 'off',
            autoCapitalize: 'none',
            spellCheck: false,
          }}
          hint={t(
            'The username and email must be unique within this organization.'
          )}
        />
        <FormField
          control={form.control}
          name='password'
          render={({ field }) => (
            <FormItem className='min-w-0'>
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <FormLabel>{t('Initial password')}</FormLabel>
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  onClick={generatePassword}
                >
                  {t('Generate strong password')}
                </Button>
              </div>
              <div className='flex min-w-0 items-center gap-2'>
                <FormControl>
                  <PasswordInput
                    {...field}
                    className='min-w-0 flex-1'
                    autoComplete='new-password'
                  />
                </FormControl>
                {field.value && (
                  <CopyButton
                    value={field.value}
                    aria-label={t('Copy initial password')}
                  />
                )}
              </div>
              <FormDescription>
                {t('Use 15–128 characters or generate a strong password.')}
              </FormDescription>
              <FormMessage />
            </FormItem>
          )}
        />
        <div className='grid gap-4 sm:grid-cols-2'>
          <PlatformField
            name='display_name'
            label={t('Display name (optional)')}
          />
          <PlatformField
            name='email'
            label={t('Email (optional)')}
            input={{ type: 'email' }}
          />
        </div>
        {form.formState.errors.root?.identity?.message && (
          <Alert variant='destructive'>
            <AlertDescription>
              {form.formState.errors.root.identity.message}
            </AlertDescription>
          </Alert>
        )}
        <Limits type={type} quota={quota} />
      </WriteDialog>
    </Form>
  )
}

function AdministratorAccess(props: { org: Organization; close: () => void }) {
  const { t } = useTranslation()
  const platform = usePlatform()
  const { saved } = platform
  const write = useEnterpriseWrite()
  const org = props.org
  const contracted = useQuery({
    queryKey: [...platform.key, 'admin-groups', org.id],
    enabled: platform.can('contract_read') && platform.channels,
    gcTime: 0,
    retry: false,
    queryFn: async () => {
      const versions = await getEnterprise<Versions>(
        `${organizationsPath}/${org.id}/contracts`
      )
      const allowed = new Set(
        versions.current.groups
          .filter((row) => row.enabled)
          .map((row) => row.model_group_id)
      )
      const groups = await getEnterprise<ModelGroup[]>(modelGroupsPath)
      return groups
        .filter((g) => g.enabled && allowed.has(g.id))
        .map((g) => ({ value: String(g.id), label: `${g.name} · #${g.id}` }))
    },
  })
  const options = contracted.data
  const form = useForm({
    resolver: zodResolver(grantsSchema),
    defaultValues: {
      limit_type: org.admin_limit_type,
      limit_quota: String(org.admin_limit_quota),
      group_ids: org.admin_group_ids.join(', '),
      reason: '',
    },
  })
  const [type, quota] = useWatch({
    control: form.control,
    name: ['limit_type', 'limit_quota'],
  })
  const submit = useMutation({
    retry: false,
    mutationFn: (values: z.infer<typeof grantsSchema>) =>
      write(
        'patch',
        `${organizationsPath}/${org.id}`,
        {
          action: 'admin_grants',
          admin_member_id: org.admin_member_id,
          limit_type: values.limit_type,
          limit_quota:
            values.limit_type === 'unlimited' ? 0 : Number(values.limit_quota),
          group_ids: splitList(values.group_ids).map(Number),
          reason: values.reason,
        },
        {
          action: 'admin_grants',
          organizationID: org.id,
          targetID: org.admin_member_id,
        }
      ),
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <WriteDialog
        title={t('Administrator access')}
        description={`${org.name} · #${org.admin_member_id}`}
        pending={submit.isPending}
        submit={t('Save')}
        close={props.close}
        onSubmit={form.handleSubmit((values) => submit.mutate(values))}
      >
        {options ? (
          <FormField
            control={form.control}
            name='group_ids'
            render={({ field }) => (
              <FormItem>
                <FormLabel>{t('Model groups')}</FormLabel>
                <FormControl>
                  <MultiSelect
                    options={options}
                    selected={splitList(field.value)}
                    onChange={(values) => field.onChange(values.join(','))}
                  />
                </FormControl>
                <FormMessage />
              </FormItem>
            )}
          />
        ) : (
          <PlatformField
            name='group_ids'
            label={t('Model group IDs')}
            hint={t(
              'Separate IDs from the active contract with commas. Leave blank to revoke all groups.'
            )}
          />
        )}
        <Limits type={type} quota={quota} />
      </WriteDialog>
    </Form>
  )
}

function ServiceStatus(props: { org: Organization; close: () => void }) {
  const { t } = useTranslation()
  const { saved } = usePlatform()
  const write = useEnterpriseWrite()
  const paused = props.org.status === 'suspended'
  const action = paused ? 'resume' : 'suspend'
  const title = paused ? t('Resume service') : t('Suspend service')
  const form = useForm({
    resolver: zodResolver(z.object({ reason: reasonField })),
    defaultValues: { reason: '' },
  })
  const submit = useMutation({
    retry: false,
    mutationFn: (reason: string) =>
      write(
        'patch',
        `${organizationsPath}/${props.org.id}`,
        { action, reason },
        { action, organizationID: props.org.id }
      ),
    onSuccess: () => {
      props.close()
      saved()
    },
  })
  return (
    <Form {...form}>
      <ConfirmDialog
        open
        title={title}
        confirmText={title}
        destructive={!paused}
        isLoading={submit.isPending}
        onOpenChange={(open) => {
          if (!open && !submit.isPending) props.close()
        }}
        desc={
          paused
            ? t('Restore service for {{name}}?', { name: props.org.name })
            : t(
                'Block new requests from {{name}}? Reconciliation stays available.',
                { name: props.org.name }
              )
        }
        handleConfirm={() =>
          void form.handleSubmit((values) => submit.mutate(values.reason))()
        }
      >
        <ReasonField />
      </ConfirmDialog>
    </Form>
  )
}
