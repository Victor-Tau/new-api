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

import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import { reasonField } from '@/features/enterprise/lib/platform'
import { WriteDialog } from '@/features/enterprise/platform-form'
import { hasPermission } from '@/lib/admin-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { manageUser } from '../api'
import { USER_STATUS } from '../constants'
import { getUserActionMessage } from '../lib'
import type { User } from '../types'
import { useUsers } from './users-provider'

const schema = z.object({ reason: reasonField })

export function RetailStateAction(props: { user: User; version: number }) {
  const { t } = useTranslation()
  const viewer = useAuthStore((state) => state.auth.user)
  const users = useUsers()
  const [operation, setOperation] = useState('')
  const form = useForm<z.infer<typeof schema>>({
    resolver: zodResolver(schema),
    defaultValues: { reason: '' },
  })
  if (!hasPermission(viewer, 'retail', 'write')) return null
  const disable = props.user.status !== USER_STATUS.DISABLED
  const action = disable ? 'disable' : 'enable'
  const title = disable
    ? t('Verify to disable user')
    : t('Verify to enable user')
  const description = t(
    'Confirm your identity before changing the account {{username}}.',
    { username: props.user.username }
  )
  const submit = form.handleSubmit(async (values) => {
    try {
      const proof = await users.requestVerification({
        scope: 'admin.user.manage',
        context: { user_id: props.user.id, action },
        title,
        description,
      })
      if (!proof) return
      requireServerSuccess(
        await manageUser(props.user.id, action, proof.proof_token, {
          expected_version: props.version,
          reason: values.reason,
          operation_id: operation,
        })
      )
      toast.success(t(getUserActionMessage(action)))
      setOperation('')
      users.triggerRefresh()
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t('Failed to {{action}} user', { action })
      )
    }
  })
  return (
    <>
      <Button
        variant='outline'
        size='sm'
        disabled={form.formState.isSubmitting}
        onClick={() => {
          form.reset()
          setOperation(crypto.randomUUID())
        }}
      >
        {disable ? t('Disable') : t('Enable')}
      </Button>
      {operation && !users.verificationActive && (
        <Form {...form}>
          <WriteDialog
            title={title}
            description={description}
            submit={t('Continue')}
            pending={form.formState.isSubmitting}
            destructive={disable}
            close={() => setOperation('')}
            onSubmit={submit}
          >
            {null}
          </WriteDialog>
        </Form>
      )}
    </>
  )
}
