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
import { useId, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { SettingsSwitchField } from '@/features/system-settings/components/settings-form-layout'

import type { GatewayCommand, GatewayStatus, TransportSettings } from '../api'

type PanelProps = {
  status: GatewayStatus
  server: string
  disabled: boolean
  confirm: (command: GatewayCommand) => void
}

export function TransportPanel(props: PanelProps) {
  const { t } = useTranslation()
  const status = props.status
  const reasons = {
    alias_mismatch: t(
      'The SSH server and the CPR profile point to different gateways. Check the alias and private address.'
    ),
    invalid_profile: t(
      'Check the CPR profile, private addresses and TLS files'
    ),
    unavailable: t(
      'Cannot read transport settings. Check the gateway connection and TLS certificates.'
    ),
    upgrade: t('Sync the gateway update to manage transport settings.'),
    out_of_sync: t(
      'New API and the Rust gateway differ. Review the gateway values below and save to sync both sides.'
    ),
    ready: '',
  }
  const message = status.transport_status && reasons[status.transport_status]
  return (
    <section className='bg-card space-y-3 rounded-xl border p-4'>
      <h3 className='font-semibold'>{t('Transport settings')}</h3>
      {message && (
        <Alert>
          <AlertDescription>{message}</AlertDescription>
        </Alert>
      )}
      {status.transport && (
        <TransportEditor {...props} initial={status.transport} />
      )}
    </section>
  )
}

function TransportEditor(props: PanelProps & { initial: TransportSettings }) {
  const { t } = useTranslation()
  const id = useId()
  const [draft, update] = useState(props.initial)
  const locked = props.disabled || !props.status.sha256
  const toggles = [
    ['allow_cache', t('Allow short-term request caching')],
    ['multi_copy', t('Copy multiple matching ranges')],
    ['moved_images', t('Reuse images moved within a request')],
    ['chat', t('Chat Completions')],
    ['private_ws', t('Private WebSocket')],
  ] as const
  const limits = [
    ['max_cache_mib', t('Maximum cache size (MiB)'), 128],
    ['ttl_seconds', t('Cache lifetime (seconds)'), 60],
  ] as const
  const valid = limits.every(
    ([field, , max]) =>
      Number.isInteger(draft[field]) && draft[field] >= 1 && draft[field] <= max
  )
  const changed = Object.keys(props.initial).some(
    (field) =>
      draft[field as keyof TransportSettings] !==
      props.initial[field as keyof TransportSettings]
  )
  const canSave =
    valid && (changed || props.status.transport_status === 'out_of_sync')
  return (
    <>
      <div className='grid items-start gap-x-6 divide-y sm:grid-cols-2 sm:divide-y-0'>
        {toggles.map(([field, label]) => (
          <SettingsSwitchField
            key={field}
            controlId={id + field}
            label={label}
            checked={draft[field]}
            disabled={
              locked ||
              (!draft.allow_cache &&
                (field === 'multi_copy' || field === 'moved_images'))
            }
            onCheckedChange={(value) => update({ ...draft, [field]: value })}
          />
        ))}
      </div>
      <div className='grid gap-4 sm:grid-cols-2'>
        {limits.map(([field, label, max]) => (
          <div className='space-y-2' key={field}>
            <Label htmlFor={id + field}>{label}</Label>
            <Input
              type='number'
              id={id + field}
              value={Number.isNaN(draft[field]) ? '' : draft[field]}
              disabled={locked}
              min={1}
              max={max}
              step={1}
              required
              aria-invalid={
                !Number.isInteger(draft[field]) ||
                draft[field] < 1 ||
                draft[field] > max
              }
              onChange={(event) =>
                update({ ...draft, [field]: event.currentTarget.valueAsNumber })
              }
            />
          </div>
        ))}
      </div>
      <p className='text-muted-foreground text-xs'>
        {t(
          'Set 1–128 MiB and 1–60 seconds. Caching also requires channel approval.'
        )}
      </p>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <Button
          variant='outline'
          disabled={locked}
          onClick={() =>
            props.confirm({
              action: 'clear',
              alias: props.server,
              sha256: '',
              replacement: '',
            })
          }
        >
          {t('Clear cache')}
        </Button>
        <Button
          disabled={locked || !canSave}
          onClick={() =>
            props.confirm({
              action: 'configure',
              alias: props.server,
              sha256: props.status.sha256,
              replacement: '',
              transport: draft,
            })
          }
        >
          {t('Save and sync')}
        </Button>
      </div>
    </>
  )
}
