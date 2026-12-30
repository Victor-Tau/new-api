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
import { createSectionRegistry } from '@/features/system-settings/utils/section-registry'
import { hasPermission } from '@/lib/admin-permissions'
import { ROLE } from '@/lib/roles'
import { splitPlatform } from '@/lib/site'
import type { AuthUser } from '@/stores/auth-store'

/**
 * Dashboard page section definitions
 */
const DASHBOARD_SECTIONS = [
  {
    id: 'overview',
    titleKey: 'Overview',
    build: () => null,
  },
  {
    id: 'models',
    titleKey: 'Model Call Analytics',
    build: () => null,
  },
  {
    id: 'flow',
    titleKey: 'Flow',
    build: () => null,
  },
  {
    id: 'users',
    titleKey: 'User Analytics',
    adminOnly: true,
    build: () => null,
  },
  {
    id: 'architecture',
    titleKey: 'System architecture',
    adminOnly: true,
    build: () => null,
  },
] as const

export type DashboardSectionId = (typeof DASHBOARD_SECTIONS)[number]['id']

const dashboardRegistry = createSectionRegistry<
  DashboardSectionId,
  Record<string, never>,
  []
>({
  sections: DASHBOARD_SECTIONS,
  defaultSection: 'overview',
  basePath: '/dashboard',
  urlStyle: 'path',
})

export const DASHBOARD_SECTION_IDS = dashboardRegistry.sectionIds
export const DASHBOARD_DEFAULT_SECTION = dashboardRegistry.defaultSection

export const getDashboardSection = dashboardRegistry.getSectionMeta

export function canViewArchitecture(user: AuthUser | null) {
  return (
    splitPlatform &&
    !!user &&
    user.role >= ROLE.ADMIN &&
    (hasPermission(user, 'retail', 'logs') ||
      hasPermission(user, 'organization', 'logs'))
  )
}

export function dashboardTabs(user: AuthUser | null) {
  return DASHBOARD_SECTION_IDS.filter((id) => {
    if (id === 'overview') return false
    if (id === 'architecture') return canViewArchitecture(user)
    if (splitPlatform && !hasPermission(user, 'retail', 'logs')) return false
    const section = getDashboardSection(id)
    return !('adminOnly' in section) || (user?.role ?? ROLE.GUEST) >= ROLE.ADMIN
  })
}
