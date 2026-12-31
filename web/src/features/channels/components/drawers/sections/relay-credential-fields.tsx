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
import { useEffect, useId } from 'react'
import { Controller, useFieldArray, useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { z } from 'zod'

import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import { isCodexCredential } from '../../../lib/channel-form'

export type RelayCredential = {
  keys: string[]
  disabled: number[]
  mode: 'random' | 'polling' | ''
  allowed_origins: string[]
  allow_http: boolean
}

function origins(raw: string) {
  return raw
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean)
}

function validOrigin(value: string, allowHttp: boolean) {
  if (!/^https?:\/\/[^/?#@\\\s]+$/.test(value)) return false
  try {
    const url = new URL(value)
    return url.protocol === 'https:' || allowHttp
  } catch {
    return false
  }
}

export function RelayCredentialFields(props: {
  origin: string
  type: number
  fixedMode: boolean
  dirty: boolean
  onCancel: () => void
  onSave: (credential: RelayCredential) => void
}) {
  const { t, i18n } = useTranslation()
  const id = useId()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const codex = props.type === 57
  const schema = z
    .object({
      keys: z
        .array(
          z.object({
            value: z
              .string()
              .trim()
              .min(1, t('Enter an upstream key'))
              .refine(
                (key) => props.type !== 1 || !/\s/.test(key),
                t('OpenAI keys cannot contain whitespace.')
              )
              .refine(
                (key) => !codex || isCodexCredential(key),
                t(
                  'Codex credential must be a JSON object with access_token and account_id'
                )
              ),
            disabled: z.boolean(),
          })
        )
        .min(1)
        .max(codex ? 1 : 65536),
      mode: z.enum(['random', 'polling']),
      origins: z.string(),
      allowHttp: z.boolean(),
    })
    .superRefine((data, ctx) => {
      if (data.keys.every((key) => key.disabled)) {
        ctx.addIssue({
          code: 'custom',
          path: ['keys', 0, 'disabled'],
          message: t('Keep at least one key enabled.'),
        })
      }
      if (props.origin.startsWith('http://') && !data.allowHttp) {
        ctx.addIssue({
          code: 'custom',
          path: ['allowHttp'],
          message: t('This saved address requires explicit HTTP permission.'),
        })
      }
      if (
        origins(data.origins).some(
          (value) => !validOrigin(value, data.allowHttp)
        )
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['origins'],
          message: t(
            'Enter one allowed origin per line without paths, credentials or query parameters.'
          ),
        })
      }
    })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      keys: [{ value: '', disabled: false }],
      mode: 'random',
      origins: '',
      allowHttp: false,
    },
  })
  const {
    register,
    control,
    handleSubmit,
    setFocus,
    formState: { errors },
  } = form
  const keys = useFieldArray({ control, name: 'keys' })
  useEffect(() => {
    setFocus('keys.0.value')
  }, [setFocus])
  const submit = handleSubmit((data) => {
    props.onSave({
      keys: data.keys.map((row) => row.value),
      disabled: data.keys.flatMap((row, index) =>
        row.disabled ? [index] : []
      ),
      mode: !props.fixedMode && data.keys.length > 1 ? data.mode : '',
      allowed_origins: origins(data.origins),
      allow_http: data.allowHttp,
    })
  })
  return (
    <div
      className='grid min-w-0 gap-3'
      onKeyDown={(event) => {
        if (event.key === 'Enter' && event.target instanceof HTMLInputElement) {
          event.preventDefault()
        }
      }}
    >
      <p className='text-muted-foreground text-sm'>
        {t(
          'This replaces all keys and allowed origins for the saved channel. Stored keys cannot be shown.'
        )}
      </p>
      {keys.fields.map((row, index) => {
        const number = formatNumber(index + 1, locale)
        const keyId = `${id}-key-${index}`
        const error = errors.keys?.[index]
        return (
          <div key={row.id} className='grid min-w-0 gap-2'>
            <Label htmlFor={keyId}>
              {t('Upstream key {{number}}', { number })}
            </Label>
            <Input
              id={keyId}
              type='password'
              autoComplete='new-password'
              spellCheck={false}
              aria-invalid={!!error?.value}
              aria-describedby={error?.value ? `${keyId}-error` : undefined}
              {...register(`keys.${index}.value`)}
            />
            <FieldError id={`${keyId}-error`}>
              {error?.value?.message}
            </FieldError>
            {(keys.fields.length > 1 || error?.disabled) && (
              <div className='flex flex-wrap items-center justify-between gap-2'>
                <Label>
                  <Controller
                    control={control}
                    name={`keys.${index}.disabled`}
                    render={({ field }) => (
                      <Checkbox
                        checked={field.value}
                        onCheckedChange={field.onChange}
                        aria-invalid={!!error?.disabled}
                      />
                    )}
                  />
                  {t('Disable key {{number}}', { number })}
                </Label>
                {keys.fields.length > 1 && (
                  <Button
                    size='sm'
                    variant='outline'
                    type='button'
                    onClick={() => keys.remove(index)}
                  >
                    {t('Remove')}
                  </Button>
                )}
              </div>
            )}
            <FieldError>{error?.disabled?.message}</FieldError>
          </div>
        )
      })}
      {!codex && (
        <Button
          type='button'
          variant='outline'
          disabled={keys.fields.length >= 65536}
          onClick={() => keys.append({ value: '', disabled: false })}
        >
          {t('Add key')}
        </Button>
      )}
      {keys.fields.length > 1 && !props.fixedMode && (
        <Label className='flex-wrap'>
          {t('Multi-Key Strategy')}
          <NativeSelect {...register('mode')}>
            <NativeSelectOption value='random'>
              {t('Random')}
            </NativeSelectOption>
            <NativeSelectOption value='polling'>
              {t('Polling')}
            </NativeSelectOption>
          </NativeSelect>
        </Label>
      )}
      <Label htmlFor={id}>{t('Additional allowed origins')}</Label>
      <Textarea
        id={id}
        rows={2}
        placeholder='https://api.example.com'
        autoComplete='off'
        aria-invalid={!!errors.origins}
        {...register('origins')}
      />
      <FieldError>{errors.origins?.message}</FieldError>
      <Label className='leading-snug'>
        <Controller
          control={control}
          name='allowHttp'
          render={({ field }) => (
            <Checkbox
              checked={field.value}
              onCheckedChange={field.onChange}
              aria-invalid={!!errors.allowHttp}
            />
          )}
        />
        {t('Allow unencrypted HTTP. Keys may be exposed in transit.')}
      </Label>
      <FieldError>{errors.allowHttp?.message}</FieldError>
      <div className='flex flex-wrap gap-2'>
        <Button
          type='button'
          disabled={props.dirty}
          onClick={() => void submit()}
        >
          {t('Save credentials')}
        </Button>
        <Button type='button' variant='outline' onClick={props.onCancel}>
          {t('Cancel')}
        </Button>
      </div>
    </div>
  )
}
