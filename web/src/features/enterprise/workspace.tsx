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
import { Link } from '@tanstack/react-router'
import { LogOut, Menu, ShieldCheck } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { LanguageSwitcher } from '@/components/language-switcher'
import { SystemBrand } from '@/components/layout/components/system-brand'
import { AnimatedOutlet } from '@/components/page-transition'
import { SignOutDialog } from '@/components/sign-out-dialog'
import { SkipToMain } from '@/components/skip-to-main'
import { ThemeSwitch } from '@/components/theme-switch'
import { Button } from '@/components/ui/button'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { SidebarProvider } from '@/components/ui/sidebar'
import { LayoutProvider } from '@/context/layout-provider'
import { SearchProvider } from '@/context/search-provider'
import { useSidebarData } from '@/hooks/use-sidebar-data'
import { ROLE } from '@/lib/roles'
import { siteKind, siteRoot } from '@/lib/site'
import { useAuthStore } from '@/stores/auth-store'

function AdministrationMenu() {
  const { t } = useTranslation()
  const role = useAuthStore((s) => s.auth.user?.role ?? ROLE.GUEST)
  const { navGroups } = useSidebarData()
  const items =
    navGroups
      .find((group) => group.id === 'admin')
      ?.items.filter(
        (item) => item.url && role >= (item.requiredRole ?? ROLE.ADMIN)
      ) ?? []
  if (!items.length) return null
  return (
    <DropdownMenu>
      <DropdownMenuTrigger
        render={<Button size='sm' variant='outline' aria-label={t('Admin')} />}
      >
        <Menu />
        <span className='hidden sm:inline'>{t('Admin')}</span>
      </DropdownMenuTrigger>
      <DropdownMenuContent align='end'>
        {items.map((item) => (
          <DropdownMenuItem key={item.url} render={<Link to={item.url} />}>
            {item.title}
          </DropdownMenuItem>
        ))}
      </DropdownMenuContent>
    </DropdownMenu>
  )
}

export function EnterpriseWorkspace({ children }: { children?: ReactNode }) {
  const { t } = useTranslation()
  const [signOut, setSignOut] = useState(false)
  return (
    <LayoutProvider>
      <SearchProvider>
        <SidebarProvider
          defaultOpen={false}
          className='h-svh flex-col overflow-hidden'
        >
          <SkipToMain />
          <header className='bg-background flex w-full items-center justify-between gap-2 border-b px-2 py-2 sm:px-5'>
            <nav
              aria-label={t('Overview')}
              className='flex min-w-0 items-center gap-2'
            >
              <div className='hidden max-w-48 shrink-0 truncate md:block'>
                <SystemBrand variant='inline' />
              </div>
              <Link
                to='/dashboard/$section'
                params={{ section: 'overview' }}
                className='hover:text-primary truncate rounded-md px-2 py-1 text-sm font-semibold'
              >
                {siteKind === 'platform'
                  ? t('Platform administration')
                  : decodeURIComponent(siteRoot.slice(1, -1))}
              </Link>
            </nav>
            <div className='flex shrink-0 items-center gap-1'>
              {siteKind === 'platform' && <AdministrationMenu />}
              <Button
                variant='ghost'
                size='sm'
                aria-label={t('Security & Access')}
                render={<Link to='/security' />}
              >
                <ShieldCheck />
                <span className='hidden sm:inline'>
                  {t('Security & Access')}
                </span>
              </Button>
              <LanguageSwitcher />
              <ThemeSwitch />
              <Button
                variant='ghost'
                size='icon'
                aria-label={t('Sign out')}
                onClick={() => setSignOut(true)}
              >
                <LogOut />
              </Button>
            </div>
          </header>
          <main
            id='content'
            className='@container/content flex min-h-0 flex-1 flex-col overflow-hidden'
          >
            {children ?? <AnimatedOutlet />}
          </main>
          <SignOutDialog open={signOut} onOpenChange={setSignOut} />
        </SidebarProvider>
      </SearchProvider>
    </LayoutProvider>
  )
}
