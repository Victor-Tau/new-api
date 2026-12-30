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
import { useState } from 'react'
import { useForm, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { Turnstile } from '@/components/turnstile'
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
import { Input } from '@/components/ui/input'
import { useTurnstile } from '@/features/auth/hooks/use-turnstile'
import { encryptPassword } from '@/features/auth/lib/password-encryption'
import { api } from '@/lib/http-client'
import {
  accountPasswordSchema,
  PASSWORD_REQUIREMENTS,
} from '@/lib/password-policy'
import { requireServerSuccess } from '@/lib/server-error-message'

import { organizationBase, useOrganizationData } from './lib/organization'

export function ActivationDialog({
  token,
  multiple,
  onClose,
}: {
  token: string
  multiple?: boolean
  onClose: () => void
}) {
  const { t } = useTranslation()
  return (
    <Dialog
      open={Boolean(token)}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
      title={t('Member activation code')}
      description={
        multiple
          ? t(
              'Share privately with multiple members. Each can create one new account per username within 15 minutes.'
            )
          : t(
              'Send this code privately to the account owner. It expires in 15 minutes and can be used once.'
            )
      }
      contentClassName='sm:max-w-lg'
    >
      <div className='bg-muted/40 flex items-center gap-3 rounded-lg border p-3'>
        <PasswordInput
          readOnly
          value={token}
          autoComplete='off'
          className='min-w-0 flex-1'
          aria-label={t('Activation code')}
        />
        <CopyButton
          value={token}
          variant='outline'
          aria-label={t('Copy activation code')}
        />
      </div>
    </Dialog>
  )
}

export function OrganizationSignup(props: { encrypted: boolean }) {
  const policy = useOrganizationData<{ enabled: boolean }>(
    `${organizationBase}/registration`
  )
  const verification = useTurnstile()
  if (!policy.isSuccess || policy.data.enabled !== true) return null
  return (
    <ActivateAccount encrypted={props.encrypted} registration={verification} />
  )
}

export function ActivateAccount(props: {
  registration?: ReturnType<typeof useTurnstile>
  encrypted: boolean
  passwordChange?: { token: string; close: () => void; administrator?: boolean }
}) {
  const { t } = useTranslation()
  const operator = props.passwordChange?.administrator
  const [open, setOpen] = useState(Boolean(props.passwordChange))
  const schema = z
    .object({
      token: props.registration
        ? z.literal('')
        : z.string().trim().min(1, t('Enter the activation code')).max(128),
      username: z.string().trim().max(20, t('Use at most 20 characters')),
      password: accountPasswordSchema,
      confirm: z.string(),
    })
    .refine(
      (values) =>
        (!props.registration && !values.token.startsWith('join.')) ||
        !!values.username,
      {
        message: t('Enter a username'),
        path: ['username'],
      }
    )
    .refine((values) => values.password === values.confirm, {
      message: t('Passwords do not match'),
      path: ['confirm'],
    })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: {
      token: props.passwordChange?.token ?? '',
      username: '',
      password: '',
      confirm: '',
    },
  })
  const close = () => {
    setOpen(false)
    form.reset()
    props.passwordChange?.close()
  }
  const join = useWatch({ control: form.control, name: 'token' })
    .trim()
    .startsWith('join.')
  const submit = form.handleSubmit(async ({ token, username, password }) => {
    const turnstile = props.registration?.consumeTurnstileToken()
    if (turnstile === null) return
    try {
      const credentials = props.encrypted
        ? await encryptPassword(password)
        : { password }
      const path = operator
        ? '/api/admin/administrators/recovery'
        : '/api/organization/activate'
      const response = await api.post(
        props.registration ? '/api/organization/register' : path,
        {
          ...credentials,
          ...(!props.registration && { token }),
          ...((join || props.registration) && { username }),
        },
        {
          skipAuthRefresh: true,
          skipErrorHandler: true,
          params: turnstile ? { turnstile } : undefined,
        }
      )
      if (requireServerSuccess(response.data)?.success !== true) {
        throw new Error()
      }
      close()
      toast.success(t('Account activated. Sign in with your new password.'))
    } catch {
      if (props.registration) {
        form.setError('root', {
          message: t(
            'Registration failed. Check your username or contact the organization administrator.'
          ),
        })
        return
      }
      if (operator) {
        form.setError('root', {
          message: t('Password reset link is invalid or has expired'),
        })
        return
      }
      form.setError('root', {
        message: props.passwordChange
          ? t(
              'Choose a different password. If the request expired, sign in again with your initial password.'
            )
          : t(
              'Activation failed. Check the code or ask your administrator for a new one.'
            ),
      })
    }
  })
  const title = props.registration
    ? t('Sign up')
    : t('Activate organization account')
  const description = props.registration
    ? t('Choose a username and password for this organization.')
    : t('Enter the code from your administrator and choose a password.')
  const submitTitle = props.registration ? t('Sign up') : t('Activate account')
  const changeTitle = operator
    ? t('Reset password')
    : t('Change initial password')
  return (
    <>
      {!props.passwordChange && (
        <Button
          type='button'
          variant='outline'
          className='w-full'
          onClick={() => setOpen(true)}
        >
          {title}
        </Button>
      )}
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!value) close()
        }}
        title={props.passwordChange ? changeTitle : title}
        contentClassName='sm:max-w-md'
        description={
          props.passwordChange
            ? t('Set a password only you know, then sign in with it.')
            : description
        }
      >
        <Form {...form}>
          <form onSubmit={submit} className='space-y-4'>
            {!props.passwordChange && !props.registration && (
              <FormField
                control={form.control}
                name='token'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Activation code')}</FormLabel>
                    <FormControl>
                      <Input
                        autoComplete='one-time-code'
                        autoCapitalize='none'
                        spellCheck={false}
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {(join || props.registration) && (
              <FormField
                control={form.control}
                name='username'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Username')}</FormLabel>
                    <FormControl>
                      <Input
                        autoComplete='username'
                        autoCapitalize='none'
                        spellCheck={false}
                        {...field}
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {(['password', 'confirm'] as const).map((name) => (
              <FormField
                key={name}
                control={form.control}
                name={name}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {name === 'password'
                        ? t('New password')
                        : t('Confirm password')}
                    </FormLabel>
                    <FormControl>
                      <PasswordInput autoComplete='new-password' {...field} />
                    </FormControl>
                    {name === 'password' && (
                      <FormDescription>
                        {t(PASSWORD_REQUIREMENTS)}
                      </FormDescription>
                    )}
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
            {props.registration?.isTurnstileEnabled && (
              <Turnstile
                key={props.registration.turnstileWidgetKey}
                {...props.registration.turnstileProps}
              />
            )}
            {form.formState.errors.root && (
              <p role='alert' className='text-destructive text-sm'>
                {form.formState.errors.root.message}
              </p>
            )}
            <Button
              type='submit'
              disabled={
                form.formState.isSubmitting ||
                props.registration?.turnstileReady === false
              }
              className='w-full'
            >
              {props.passwordChange ? t('Change password') : submitTitle}
            </Button>
          </form>
        </Form>
      </Dialog>
    </>
  )
}
