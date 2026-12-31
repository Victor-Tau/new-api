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
import type { TFunction } from 'i18next'
import { Building2, Layers, TableProperties, Users, Wallet } from 'lucide-react'

import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import type { AuthUser } from '@/stores/auth-store'

const sections = {
  organizations: {
    title: (t: TFunction) => t('Organization list'),
    icon: Building2,
  },
  'organization-users': {
    title: (t: TFunction) => t('Organization members'),
    icon: Users,
  },
  'model-groups': {
    title: (t: TFunction) => t('Model permission groups'),
    icon: Layers,
  },
  pricing: {
    title: (t: TFunction) => t('Pricing matrix'),
    icon: TableProperties,
  },
  billing: { title: (t: TFunction) => t('Organization billing'), icon: Wallet },
}

export type PlatformSection = keyof typeof sections

export function isPlatformSection(value: string): value is PlatformSection {
  return Object.hasOwn(sections, value)
}

// The sidebar and direct page loads must agree before any data is requested.
export function getPlatformSections(t: TFunction, user: AuthUser | null) {
  if (!user || user.role < ROLE.ADMIN) return []
  const can = (action: string) => hasPermission(user, 'organization', action)
  const read = can('read')
  const channels = hasPermission(user, 'channel', 'read')
  const visible: Record<PlatformSection, boolean> = {
    organizations: read,
    'organization-users': read,
    'model-groups': channels,
    pricing: read && channels && can('contract_read'),
    billing:
      read &&
      ['credit', 'reverse', 'refund', 'reconcile', 'billing_read'].some(can),
  }

  return Object.keys(sections)
    .filter(isPlatformSection)
    .filter((id) => visible[id])
    .map((id) => ({
      id,
      title: sections[id].title(t),
      icon: sections[id].icon,
      url: `/dashboard/${id}`,
    }))
}
