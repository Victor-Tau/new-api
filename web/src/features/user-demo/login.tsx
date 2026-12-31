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
import { useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { siteSegment } from '@/features/enterprise/lib/platform'
import { SettingsCard } from '@/features/system-settings/components/settings-card'
import { handleServerError } from '@/lib/handle-server-error'
import { accountPasswordSchema } from '@/lib/password-policy'

import { execute, credentials, type Side } from './api'

type Challenge = { activation_token?: string; flow_token?: string }
type Fields = {
  site: string
  username: string
  password: string
  confirm: string
  code: string
}

export function DemoLogin(props: { side: Side; onLogin: () => void }) {
  const { t } = useTranslation()
  const [challenge, setChallenge] = useState<Challenge>()
  const form = useForm<Fields>({
    defaultValues: {
      site: '',
      username: '',
      password: '',
      confirm: '',
      code: '',
    },
  })
  const busy = form.formState.isSubmitting
  const enterprise = props.side === 'enterprise'
  const activating = !!challenge?.activation_token
  const verifying = !!challenge?.flow_token
  const submit = form.handleSubmit(async (values) => {
    const site = enterprise ? siteSegment(values.site.trim()) : ''
    if (enterprise && !site) {
      form.setError('site', {
        message: t('Enter a valid, non-reserved site path.'),
      })
      return
    }
    try {
      if (challenge?.activation_token) {
        const valid = accountPasswordSchema.safeParse(values.password)
        if (!valid.success) {
          form.setError('password', {
            message: t(valid.error.issues[0].message),
          })
          return
        }
        if (values.confirm !== values.password) {
          form.setError('confirm', { message: t('Passwords do not match') })
          return
        }
        await execute(props.side, {
          action: 'activate',
          site,
          body: {
            token: challenge.activation_token,
            ...(await credentials(props.side, site, values.password)),
          },
        })
        setChallenge(undefined)
        toast.success(t('Account activated. Sign in with your new password.'))
      } else {
        const result = challenge?.flow_token
          ? await execute<null | Challenge>(props.side, {
              action: 'verify',
              site,
              body: { flow_token: challenge.flow_token, code: values.code },
            })
          : await execute<null | Challenge>(props.side, {
              action: 'login',
              site,
              body: {
                username: values.username.trim(),
                ...(await credentials(props.side, site, values.password)),
              },
            })
        if (result) setChallenge(result)
        else props.onLogin()
      }
      form.reset({ ...values, password: '', confirm: '', code: '' })
    } catch (error) {
      handleServerError(error, t('Login failed'))
    }
  })
  return (
    <SettingsCard
      title={t('Sign in with a test account')}
      description={t(
        'Actions affect real customer data. Use a dedicated test account.'
      )}
      className='mx-auto mt-4 max-w-md'
    >
      <form onSubmit={submit} className='grid gap-3'>
        {enterprise && (
          <div className='grid gap-2'>
            <Label htmlFor='demo-site'>
              {t('Registered organization path')}
            </Label>
            <Input
              id='demo-site'
              required
              autoComplete='off'
              readOnly={busy || !!challenge}
              {...form.register('site')}
            />
            {form.formState.errors.site && (
              <p role='alert'>{form.formState.errors.site.message}</p>
            )}
          </div>
        )}
        <div className='grid gap-2'>
          <Label htmlFor='demo-account'>{t('Username')}</Label>
          <Input
            id='demo-account'
            required
            autoComplete='off'
            readOnly={busy || !!challenge}
            {...form.register('username')}
          />
        </div>
        {verifying ? (
          <div className='grid gap-2'>
            <Label htmlFor='demo-code'>{t('Verification code')}</Label>
            <Input
              id='demo-code'
              required
              autoComplete='one-time-code'
              {...form.register('code')}
            />
          </div>
        ) : (
          <div className='grid gap-2'>
            <Label htmlFor='demo-password'>
              {activating ? t('New password') : t('Password')}
            </Label>
            <PasswordInput
              id='demo-password'
              required
              autoComplete={activating ? 'new-password' : 'off'}
              {...form.register('password')}
            />
            {form.formState.errors.password && (
              <p role='alert'>{form.formState.errors.password.message}</p>
            )}
            {activating && (
              <>
                <Label htmlFor='demo-confirm'>{t('Confirm password')}</Label>
                <PasswordInput
                  id='demo-confirm'
                  required
                  autoComplete='new-password'
                  {...form.register('confirm')}
                />
                {form.formState.errors.confirm && (
                  <p role='alert'>{form.formState.errors.confirm.message}</p>
                )}
              </>
            )}
          </div>
        )}
        <Button type='submit' disabled={busy}>
          {activating ? t('Activate account') : t('Sign in to demo')}
        </Button>
        {challenge && (
          <Button
            type='button'
            variant='outline'
            disabled={busy}
            onClick={() => {
              form.reset()
              setChallenge(undefined)
            }}
          >
            {t('Cancel')}
          </Button>
        )}
      </form>
    </SettingsCard>
  )
}
