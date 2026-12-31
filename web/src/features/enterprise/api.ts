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
import { t } from 'i18next'
import { createContext, useCallback, useContext } from 'react'

import type { useSecureVerification } from '@/features/auth/secure-verification'
import { getFreshAuthHeaders } from '@/lib/auth-session'
import { api } from '@/lib/http-client'
import { requireServerSuccess } from '@/lib/server-error-message'
import { siteID } from '@/lib/site'

type Verification = ReturnType<
  typeof useSecureVerification
>['requestVerification']
export const EnterpriseVerification = createContext<Verification | null>(null)

interface ProofRequest {
  action: string
  organizationID: number
  targetID?: number
  description?: string
  signal?: AbortSignal
}

interface Result<T> {
  success: boolean
  data: T
  message?: string
}
function unwrap<T>(result: Result<T>) {
  if (requireServerSuccess(result)?.success !== true) {
    throw new Error(t('Invalid server response'))
  }
  return result.data
}

export async function getEnterprise<T>(
  path: string,
  params?: Record<string, unknown>
): Promise<T> {
  const result = await api.get<Result<T>>(path, {
    params,
    disableDuplicate: true,
  })
  return unwrap(result.data)
}

export async function exportEnterprise(
  path: string,
  params?: Record<string, unknown>
) {
  const result = await api.get<Blob>(path, {
    params,
    disableDuplicate: true,
    responseType: 'blob',
  })
  if (!result.data.type.startsWith('text/csv')) {
    throw new Error(t('Invalid server response'))
  }
  const href = URL.createObjectURL(result.data)
  const a = document.createElement('a')
  a.href = href
  a.download = path.includes('/ledger/') ? 'ledger.csv' : 'usage.csv'
  a.click()
  window.setTimeout(() => URL.revokeObjectURL(href), 1000)
}

export async function enterpriseOperation(proof: ProofRequest, raw: string) {
  const digest = await crypto.subtle.digest(
    'SHA-256',
    new TextEncoder().encode(raw)
  )
  return {
    scope: 'organization.manage' as const,
    context: {
      site_id: siteID,
      organization_id: proof.organizationID,
      target_id: proof.targetID ?? 0,
      action: proof.action,
      payload_sha256: Array.from(new Uint8Array(digest), (n) =>
        n.toString(16).padStart(2, '0')
      ).join(''),
    },
  }
}

// Freeze the exact JSON once. Axios must not re-serialize it after the
// administrator has confirmed that command in the verification dialog.
export function useEnterpriseWrite() {
  const verify = useContext(EnterpriseVerification)
  return useCallback(
    async <T>(
      method: 'post' | 'put' | 'patch' | 'delete',
      path: string,
      body: unknown,
      proof?: ProofRequest
    ): Promise<T> => {
      const raw = JSON.stringify(body ?? {})
      const headers: Record<string, string> = {
        'Content-Type': 'application/json',
      }
      if (proof) {
        if (!verify) throw new Error(t('Verification unavailable'))
        await getFreshAuthHeaders()
        const operation = await enterpriseOperation(proof, raw)
        proof.signal?.throwIfAborted()
        const receipt = await verify({
          ...operation,
          title: t('Confirm this change'),
          description: proof.description,
        })
        proof.signal?.throwIfAborted()
        if (!receipt) throw new Error(t('Verification cancelled'))
        headers['X-Security-Proof'] = receipt.proof_token
      }
      const result = await api.request<Result<T>>({
        method,
        url: path,
        data: raw,
        headers,
        transformRequest: [(value: string) => value],
        singleUseAuthorization: Boolean(proof),
      })
      return unwrap(result.data)
    },
    [verify]
  )
}
