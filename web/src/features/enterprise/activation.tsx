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
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import { encryptPassword } from '@/features/auth/lib/password-encryption'
import { api } from '@/lib/http-client'
import { requireServerSuccess } from '@/lib/server-error-message'

export function ActivationDialog({
  token,
  onClose,
}: {
  token: string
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
      description={t(
        'Send this code privately to the account owner. It expires in 15 minutes and can be used once.'
      )}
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

export function ActivateAccount({ encrypted }: { encrypted: boolean }) {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const schema = z
    .object({
      token: z.string().trim().min(1, t('Enter the activation code')).max(128),
      password: z.string().refine((password) => {
        const count = Array.from(password).length
        return count >= 8 && count <= 128
      }, t('Password must contain between 8 and 128 characters.')),
      confirm: z.string(),
    })
    .refine((values) => values.password === values.confirm, {
      message: t('Passwords do not match'),
      path: ['confirm'],
    })
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { token: '', password: '', confirm: '' },
  })
  const close = () => {
    setOpen(false)
    form.reset()
  }
  const submit = form.handleSubmit(async ({ token, password }) => {
    try {
      const credentials = encrypted
        ? await encryptPassword(password)
        : { password }
      const response = await api.post(
        '/api/organization/activate',
        { token, ...credentials },
        { skipAuthRefresh: true, skipErrorHandler: true }
      )
      if (requireServerSuccess(response.data)?.success !== true)
        throw new Error()
      close()
      toast.success(t('Account activated. Sign in with your new password.'))
    } catch {
      form.setError('root', {
        message: t(
          'Activation failed. Check the code or ask your administrator for a new one.'
        ),
      })
    }
  })
  return (
    <>
      <Button
        type='button'
        variant='outline'
        className='w-full'
        onClick={() => setOpen(true)}
      >
        {t('Activate organization account')}
      </Button>
      <Dialog
        open={open}
        onOpenChange={(value) => {
          if (!value) close()
        }}
        title={t('Activate organization account')}
        contentClassName='sm:max-w-md'
        description={t(
          'Enter the code from your administrator and choose a password.'
        )}
      >
        <Form {...form}>
          <form onSubmit={submit} className='space-y-4'>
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
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
            {form.formState.errors.root && (
              <p role='alert' className='text-destructive text-sm'>
                {form.formState.errors.root.message}
              </p>
            )}
            <Button
              type='submit'
              disabled={form.formState.isSubmitting}
              className='w-full'
            >
              {t('Activate account')}
            </Button>
          </form>
        </Form>
      </Dialog>
    </>
  )
}
