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
import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  EnterpriseVerification,
  getEnterprise,
  useEnterpriseWrite,
} from '@/features/enterprise/api'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'
import { handleServerError } from '@/lib/handle-server-error'

type Field = {
  name: string
  kind: string
  min?: number
  max?: number
  value?: string
  next?: string
  configured: boolean
  managed: boolean
  pending: boolean
  secret?: boolean
  reset?: boolean
}
type Status = {
  revision: string
  phase: 'active' | 'saved' | 'failed' | 'restarting'
  fields: Field[]
}
type Action = 'save' | 'discard' | 'restart'
const path = '/api/option/service-config'

export function ServiceConfiguration() {
  const { t } = useTranslation()
  const verification = useSecureVerification()
  const [open, setOpen] = useState(false)
  const [service, setService] = useState('platform')
  const [busy, setBusy] = useState(false)
  const labels: Record<string, string> = {
    platform: t('Platform'),
    retail: t('Personal site'),
    enterprise: t('Enterprise site'),
    relay: t('Model service'),
  }
  return (
    <Collapsible
      open={open}
      onOpenChange={setOpen}
      className='rounded-xl border p-4'
    >
      <CollapsibleTrigger disabled={busy} render={<Button variant='outline' />}>
        {t('Service configuration')}
      </CollapsibleTrigger>
      <CollapsibleContent className='mt-4 space-y-4'>
        <label className='flex flex-wrap items-center gap-3 text-sm font-medium'>
          {t('Target service')}
          <NativeSelect
            value={service}
            disabled={busy}
            onChange={(e) => setService(e.target.value)}
          >
            {Object.entries(labels).map(([key, label]) => (
              <NativeSelectOption key={key} value={key}>
                {label}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        </label>
        <EnterpriseVerification value={verification.requestVerification}>
          {open && (
            <SettingsEditor
              key={service}
              service={service}
              label={labels[service]}
              busy={busy}
              onBusy={setBusy}
            />
          )}
          <SecureVerificationDialog {...verification.dialogProps} />
        </EnterpriseVerification>
      </CollapsibleContent>
    </Collapsible>
  )
}

function SettingsEditor(props: {
  service: string
  label: string
  busy: boolean
  onBusy: (value: boolean) => void
}) {
  const { t } = useTranslation()
  const write = useEnterpriseWrite()
  const client = useQueryClient()
  const [search, setSearch] = useState('')
  const [selected, setSelected] = useState('')
  const [confirm, setConfirm] = useState(false)
  const [failure, setFailure] = useState(false)
  const [waiting, setWaiting] = useState(false)
  const queryKey = ['service-configuration', props.service]
  const query = useQuery({
    queryKey,
    queryFn: () => getEnterprise<Status>(path, { service: props.service }),
    retry: false,
    gcTime: 0,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    refetchInterval: (q) =>
      q.state.data?.phase === 'restarting' ? 2000 : false,
    meta: { errorToast: false },
  })
  if (query.isPending) return <LoadingState />
  if (!query.data) return <ErrorState onRetry={() => void query.refetch()} />
  const info = query.data
  const labels = {
    active: t('Applied'),
    saved: t('Saved · restart pending'),
    failed: t('Startup failed. Previous settings restored.'),
    restarting: t('Restarting…'),
  }
  const pending = info.fields.filter((field) => field.pending)
  const matches = info.fields.filter((field) =>
    field.name.toLowerCase().includes(search.trim().toLowerCase())
  )
  const field = matches.find((item) => item.name === selected) ?? matches[0]
  const disabled =
    props.busy || query.isFetching || info.phase === 'restarting' || waiting
  const select = (name: string) => {
    setSearch('')
    setSelected(name)
  }
  const operation = {
    save: t('Save'),
    discard: t('Discard pending changes'),
    restart: t('Restart service'),
  }
  async function change(
    action: Action,
    changes?: Record<string, string | null>
  ) {
    if (disabled) return
    props.onBusy(true)
    setConfirm(false)
    setFailure(false)
    try {
      const result = await write<Status>(
        'post',
        path,
        { service: props.service, action, revision: info.revision, changes },
        {
          action: 'service_config',
          organizationID: 0,
          description: [
            props.label,
            operation[action],
            ...Object.keys(changes ?? {}),
          ].join(' · '),
        }
      )
      client.setQueryData(queryKey, result)
      if (action !== 'restart') toast.success(t('Changes saved'))
    } catch (error) {
      setFailure(true)
      if (action === 'restart') {
        // A lost reply can mean the new process is already starting. Read
        // status without replaying a write or its single-use proof.
        setWaiting(true)
        await query.refetch()
        setWaiting(false)
      }
      handleServerError(error)
    } finally {
      props.onBusy(false)
    }
  }
  return (
    <div className='min-w-0 space-y-4 text-sm'>
      <div className='flex flex-wrap items-center gap-2'>
        <strong>{props.label}</strong>
        <span
          role='status'
          className={info.phase === 'failed' ? 'text-destructive' : ''}
        >
          {labels[info.phase]}
        </span>
        <Button
          variant='outline'
          size='sm'
          disabled={props.busy || query.isFetching}
          onClick={() => {
            setFailure(false)
            void query.refetch()
          }}
        >
          {t('Refresh')}
        </Button>
      </div>
      {(query.isError || failure) && (
        <p role='alert' className='text-destructive'>
          {t('Check the service, values and revision, then refresh and retry')}
        </p>
      )}
      {pending.length > 0 && (
        <div className='space-y-3 rounded-lg border p-3'>
          <div className='flex flex-wrap items-center gap-2'>
            {pending.map((item) => (
              <Button
                key={item.name}
                variant='secondary'
                size='sm'
                className='h-auto max-w-full [overflow-wrap:anywhere] whitespace-normal'
                onClick={() => select(item.name)}
              >
                {item.name}
              </Button>
            ))}
          </div>
          <div className='flex flex-wrap gap-2'>
            <Button disabled={disabled} onClick={() => setConfirm(true)}>
              {operation.restart}
            </Button>
            <Button
              disabled={disabled}
              variant='outline'
              onClick={() => void change('discard')}
            >
              {operation.discard}
            </Button>
          </div>
        </div>
      )}
      <p className='text-muted-foreground'>
        {t(
          'Saved overrides apply after this service restarts. Reset restores the deployment value or default.'
        )}
      </p>
      <Input
        type='search'
        aria-label={t('Find a setting')}
        placeholder={t('Find a setting')}
        value={search}
        onChange={(e) => setSearch(e.target.value)}
      />
      {field ? (
        <div className='space-y-3'>
          <NativeSelect
            className='w-full max-w-full'
            aria-label={t('Setting')}
            value={field.name}
            onChange={(e) => setSelected(e.target.value)}
          >
            {matches.map((item) => (
              <NativeSelectOption key={item.name} value={item.name}>
                {item.name}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <FieldEditor
            key={field.name + info.revision}
            field={field}
            disabled={disabled}
            save={(value) => void change('save', { [field.name]: value })}
          />
        </div>
      ) : (
        <p role='status'>{t('No results found')}</p>
      )}
      <ConfirmDialog
        open={confirm}
        onOpenChange={setConfirm}
        title={operation.restart}
        desc={t(
          'Restart {{service}} to apply all saved changes? Requests may be interrupted.',
          { service: props.label }
        )}
        handleConfirm={() => void change('restart')}
        confirmText={operation.restart}
      />
    </div>
  )
}

const choices: Record<string, string[]> = {
  boolean: ['true', 'false'],
  language: ['en', 'zh-CN'],
  email: ['smtp', 'resend'],
  hash: ['argon2id', 'bcrypt'],
}

function FieldEditor(props: {
  field: Field
  disabled: boolean
  save: (value: string | null) => void
}) {
  const { t, i18n } = useTranslation()
  const field = props.field
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [value, setValue] = useState('')
  const attributes = {
    'aria-label': t('New value'),
    value,
    disabled: props.disabled,
    onChange: (e: { target: { value: string } }) => setValue(e.target.value),
  }
  const current = field.configured ? t('Configured') : t('Default')
  const next = field.reset
    ? t('Reset to default')
    : field.next || t('Configured')
  return (
    <div className='bg-muted/40 space-y-3 rounded-lg p-3'>
      <h4 className='font-medium [overflow-wrap:anywhere]'>{field.name}</h4>
      <div className='flex flex-wrap gap-2'>
        <Badge variant='outline'>
          {field.managed
            ? t('Managed override')
            : t('Deployment configuration')}
        </Badge>
        <span className='min-w-0 [overflow-wrap:anywhere] whitespace-pre-wrap'>
          {field.value || current}
        </span>
      </div>
      {field.pending && (
        <p className='[overflow-wrap:anywhere]'>
          {t('Pending')}
          {' · '}
          {next}
        </p>
      )}
      {field.kind === 'fixed' ? (
        <p className='text-muted-foreground'>
          {t('Bound to this installation. Only configuration status is shown.')}
        </p>
      ) : (
        <form
          className='space-y-3'
          onSubmit={(e) => {
            e.preventDefault()
            if (value) {
              props.save(value)
              if (field.secret) setValue('')
            }
          }}
        >
          {field.kind === 'profiles' && (
            <p>
              {t(
                'Replace the complete CPR profile list using JSON with ca_pem, cert_pem and key_pem.'
              )}
            </p>
          )}
          {field.kind === 'log' && (
            <p>{t('Log directory name within the service data directory')}</p>
          )}
          {field.kind === 'number' && field.max && (
            <p>
              {t('Choose a value between {{min}} and {{max}}.', {
                min: formatNumber(field.min ?? 0, locale),
                max: formatNumber(field.max, locale),
              })}
            </p>
          )}
          {choices[field.kind] && (
            <NativeSelect {...attributes}>
              <NativeSelectOption value=''>{t('New value')}</NativeSelectOption>
              {choices[field.kind].map((choice) => (
                <NativeSelectOption key={choice} value={choice}>
                  {choice}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          )}
          {field.kind === 'json' && (
            <Textarea {...attributes} placeholder='JSON' />
          )}
          {!choices[field.kind] && field.kind !== 'json' && (
            <Input
              {...attributes}
              type={inputType(field)}
              min={field.min ?? 0}
              max={field.max}
              step={field.kind === 'decimal' ? 'any' : undefined}
              autoComplete='off'
              spellCheck={false}
              placeholder={t('New value')}
            />
          )}
          <div className='flex flex-wrap gap-2'>
            <Button type='submit' disabled={props.disabled || !value}>
              {t('Save')}
            </Button>
            {(field.managed || field.pending) && (
              <Button
                type='button'
                variant='outline'
                disabled={props.disabled || field.reset}
                onClick={() => props.save(null)}
              >
                {t('Reset to default')}
              </Button>
            )}
          </div>
        </form>
      )}
    </div>
  )
}

function inputType(field: Field) {
  if (field.secret) return 'password'
  if (['number', 'decimal'].includes(field.kind)) return 'number'
  if (field.kind === 'url') return 'url'
  return 'text'
}
